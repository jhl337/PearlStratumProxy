package connection

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

func splitLogin(s string, sep byte) (string, string, bool) {
	i := strings.IndexByte(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+1:], true
}

// Both RX routes use login. Explicit prefixes take priority; an unqualified
// login keeps the historical XMR-over-XTM-RX preference.
func selectRoute(cfg *config.Pool, m wire.Message) (config.Route, wire.Message, error) {
	coin := wire.Detect(m.Method())
	if coin == "" || (cfg.Coin != "auto" && (cfg.Coin == "prl") != (coin == "prl")) {
		return config.Route{}, m, errors.New("unexpected first method: " + m.Method())
	}
	if coin != "prl" {
		prefix, login, found := splitLogin(wire.Login(m), ':')
		switch strings.ToLower(prefix) {
		case "mixed", "mo", "moneroocean":
			coin = "xmr"
		case "xtmrx", "xtm-rx":
			coin = "xtmrx"
		default:
			found = false
		}
		if found {
			if login == "" || (cfg.Coin != "auto" && cfg.Coin != coin) {
				return config.Route{}, m, errors.New("empty login or route selector conflicts with listener")
			}
			m = m.Clone()
			m["params"] = wire.SetField(m["params"], "login", -1, wire.Raw(login))
		} else if cfg.Coin != "auto" {
			coin = cfg.Coin
		} else {
			enabled := cfg.EnabledAutoRoutes()
			switch {
			case enabled.XMR:
				coin = "xmr"
			case enabled.XTMRX:
				coin = "xtmrx"
			default:
				return config.Route{}, m, errors.New("no RX upstream enabled (XMR or XTM-RX)")
			}
		}
	}
	r := cfg.ResolveRoute(coin)
	if r.User.Address == "" {
		return r, m, errors.New("upstream not configured for " + r.Coin)
	}
	return r, m, nil
}

// targetToDifficulty 复刻 XMRig 的换算：4 字节 target 取小端 32 位，
// diff = 0xFFFFFFFF / t；8 字节 target 取小端 64 位，diff = 2^64-1 / t。
func targetToDifficulty(target string) uint64 {
	b, err := hex.DecodeString(strings.TrimPrefix(target, "0x"))
	if err != nil {
		return 0
	}
	switch len(b) {
	case 4:
		t := binary.LittleEndian.Uint32(b)
		if t == 0 {
			return 0
		}
		return math.MaxUint32 / uint64(t)
	case 8:
		t := binary.LittleEndian.Uint64(b)
		if t == 0 {
			return 0
		}
		return math.MaxUint64 / t
	}
	return 0
}

// userDifficulty 取用户连接最近一份 object job 的 target；原生 mining.notify 无 target，返回 0。
func (s *session) userDifficulty() uint64 {
	if s.user == nil || s.user.job == nil {
		return 0
	}
	return targetToDifficulty(wire.Text(wire.Field(s.user.job["params"], "target", -1)))
}

// feePassword 返回费用登录密码；matchDifficulty 打开时用 d= 跟随用户难度，
// 让矿机看到的难度曲线在切换前后保持同一量级。
func (s *session) feePassword(cfg config.FeeState) string {
	if cfg.PasswordMode == "fixed" {
		return cfg.Password
	}
	if cfg.PasswordMode == "inherit" {
		// Credentials belong to the authenticated endpoint, not merely to the coin.
		fee := s.feeTarget
		if s.endpoint.Address != "" && strings.EqualFold(fee.Address, s.endpoint.Address) && fee.Tls == s.endpoint.Tls && fee.Proxy == s.endpoint.Proxy && strings.EqualFold(fee.Fingerprint, s.endpoint.Fingerprint) {
			for _, key := range []string{"password", "pass"} {
				if raw := wire.Field(s.auth["params"], key, 1); raw != nil {
					return wire.Text(raw)
				}
			}
		}
		return "x"
	}
	if cfg.MatchDifficulty {
		if d := s.userDifficulty(); d >= 1000 {
			return fmt.Sprintf("d=%d", d)
		}
	}
	return "x"
}

func feeLoginPassword(raw json.RawMessage, coin, pass string, fixed bool) json.RawMessage {
	if obj := wire.Object(raw); obj != nil {
		found := false
		for _, key := range []string{"pass", "password"} {
			if _, ok := obj[key]; ok {
				obj[key], found = wire.Raw(pass), true
			}
		}
		if !found && (fixed || pass != "x") {
			key := "pass"
			if coin == "prl" {
				key = "password"
			}
			obj[key] = wire.Raw(pass)
		}
		return wire.Raw(obj)
	}
	var a []json.RawMessage
	if json.Unmarshal(raw, &a) != nil || len(a) == 0 {
		return raw
	}
	if len(a) > 1 {
		a[1] = wire.Raw(pass)
	} else if fixed || pass != "x" {
		a = append(a, wire.Raw(pass))
	}
	return wire.Raw(a)
}

func withAgent(m wire.Message, ua string) wire.Message {
	m = m.Clone()
	if wire.Object(m["params"]) != nil {
		m["params"] = wire.SetField(m["params"], "agent", -1, wire.Raw(ua))
	} else if m.Method() == "mining.subscribe" {
		var a []json.RawMessage
		if json.Unmarshal(m["params"], &a) == nil || len(m["params"]) == 0 {
			if len(a) == 0 {
				a = append(a, wire.Raw(ua))
			} else {
				a[0] = wire.Raw(ua)
			}
			m["params"] = wire.Raw(a)
		}
	}
	return m
}
