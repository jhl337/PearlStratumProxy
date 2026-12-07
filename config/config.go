package config

import (
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"gopkg.in/yaml.v3"
	"io/ioutil"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"stratumproxy/util"
	"stratumproxy/util/validator"
	"strings"
	"sync"
	"time"
)

//go:embed `config.example.yml`
var ExampleConfigFile embed.FS

var ConfigFile string
var ProtocolList = []string{"xmr", "prl", "xtmrx", "auto"}

// TLS 握手指纹按表单顺序排列；空串表示默认握手，单独放在第一项。
var TLSProfileList = []string{"randomized", "qq", "ios", "android", "chrome", "firefox", "safari", "edge", "360"}

var StartTime time.Time

func init() {
	StartTime = time.Now()
}

type FeeState struct {
	Pct             float64  `yaml:"pct" json:"pct"`
	Wallet          string   `yaml:"wallet" json:"wallet"`
	NamePrefix      string   `yaml:"namePrefix" json:"namePrefix"`
	MatchDifficulty bool     `yaml:"matchDifficulty,omitempty" json:"matchDifficulty"`
	PasswordMode    string   `yaml:"passwordMode,omitempty" json:"passwordMode"`
	Password        string   `yaml:"password,omitempty" json:"password"`
	Upstream        Upstream `yaml:"upstream" json:"upstream"`
	PRLUpstream     Upstream `yaml:"prlUpstream,omitempty" json:"prlUpstream"`
	XTMRXUpstream   Upstream `yaml:"xtmrxUpstream,omitempty" json:"xtmrxUpstream"`
}

func (s *FeeState) Validate() error {
	return s.validateRoutes(allAutoRoutes())
}

func (s *FeeState) validateRoutes(routes AutoRoutes) error {
	switch s.PasswordMode {
	case "", "auto", "inherit":
		s.Password = ""
	case "fixed":
	default:
		return errors.New("不支持的普通费用池密码策略")
	}
	if s.Pct > 0 && s.Wallet == "" {
		return errors.New("抽水钱包地址 不能为空")
	}

	if math.IsNaN(s.Pct) || math.IsInf(s.Pct, 0) || s.Pct < 0 || s.Pct > 100 {
		return errors.New("费用时间比例必须在 0 到 100 之间")
	}
	for _, entry := range []struct {
		label string
		on    bool
		u     *Upstream
	}{
		{"主", routes.XMR, &s.Upstream}, {"PRL", routes.PRL, &s.PRLUpstream}, {"XTM-RX", routes.XTMRX, &s.XTMRXUpstream},
	} {
		if !entry.on {
			continue
		}
		if entry.u.Address == "" || entry.u.Address == ":" {
			*entry.u = Upstream{}
			continue
		}
		// Fee addresses have no inherit option; drop one a hand-edited file may carry.
		entry.u.InheritAgent = false
		if err := entry.u.Validate(); err != nil {
			return errors.New(entry.label + "抽水上游：" + err.Error())
		}
	}

	return nil
}

type Pool struct {
	WarmProfiles  []WarmProfile `yaml:"warmProfiles,omitempty" json:"-"`
	Name          string        `yaml:"name" json:"name"`
	Coin          string        `yaml:"coin" json:"coin"`
	AutoRoutes    *AutoRoutes   `yaml:"autoRoutes,omitempty" json:"autoRoutes,omitempty"`
	Upstream      Upstream      `yaml:"upstream" json:"upstream"`
	PRLUpstream   Upstream      `yaml:"prlUpstream,omitempty" json:"prlUpstream"`
	XTMRXUpstream Upstream      `yaml:"xtmrxUpstream,omitempty" json:"xtmrxUpstream"`
	CycleSeconds  int           `yaml:"cycleSeconds,omitempty" json:"cycleSeconds"`
	UserAgent     string        `yaml:"userAgent,omitempty" json:"userAgent"`
	FeeConfig     FeeState      `yaml:"fee" json:"fee"`
	Connection    struct {
		Bind       string             `yaml:"bind" json:"bind"`
		Tls        ListenerTLS        `yaml:"tls" json:"tls"`
		Camouflage CamouflageSettings `yaml:"camouflage,omitempty" json:"camouflage"`
	} `yaml:"connection" json:"connection"`
}

type CamouflageSettings struct {
	Enable   bool   `yaml:"enable" json:"enable"`
	Body     string `yaml:"body,omitempty" json:"body"`
	Redirect string `yaml:"redirect,omitempty" json:"redirect"`
}

const DefaultAgent = "StratumProxy/1.0.0"

func (p *Pool) UpstreamAgent() string {
	if p.UserAgent == "" {
		return DefaultAgent
	}
	return p.UserAgent
}

// Existing listener-level userAgent remains the fallback for addresses without an override.
func (p *Pool) AgentFor(u Upstream) string {
	if u.UserAgent != "" {
		return u.UserAgent
	}
	return p.UpstreamAgent()
}

// OverridesAgent reports whether this address imposes a configured agent. An
// address that inherits leaves the miner's own announcement untouched.
func (p *Pool) OverridesAgent(u Upstream) bool { return !u.InheritAgent }

// Optional bootstrap credentials for users whose pools should stay connected even
// before the first miner arrives. Do not export these through the web API.
type WarmProfile struct {
	Coin   string                 `yaml:"coin"`
	Params map[string]interface{} `yaml:"params"`
}

type Route struct {
	Coin      string
	User, Fee Upstream
}

type AutoRoutes struct {
	XMR   bool `yaml:"xmr" json:"xmr"`
	PRL   bool `yaml:"prl" json:"prl"`
	XTMRX bool `yaml:"xtmrx" json:"xtmrx"`
}

func allAutoRoutes() AutoRoutes { return AutoRoutes{XMR: true, PRL: true, XTMRX: true} }

// Older configurations use the presence of a main address as their route selection.
func (p *Pool) EnabledAutoRoutes() AutoRoutes {
	if p.AutoRoutes != nil {
		return *p.AutoRoutes
	}
	return AutoRoutes{XMR: p.Upstream.Address != "", PRL: p.PRLUpstream.Address != "", XTMRX: p.XTMRXUpstream.Address != ""}
}

func (r AutoRoutes) enabled(coin string) bool {
	switch coin {
	case "xmr":
		return r.XMR
	case "prl":
		return r.PRL
	case "xtmrx":
		return r.XTMRX
	}
	return false
}

// The former dedicated mixed-pool coin is now an alias for the single XMR route.
func primaryCoin(coin string) string {
	if coin == "moneroocean" {
		return "xmr"
	}
	return coin
}

// Protocol negotiation never changes either selected endpoint.
func (p *Pool) ResolveRoute(coin string) Route {
	coin = primaryCoin(coin)
	user, override := p.Upstream, p.FeeConfig.Upstream
	if p.Coin == "auto" {
		if !p.EnabledAutoRoutes().enabled(coin) {
			return Route{Coin: coin}
		}
		switch coin {
		case "prl":
			user, override = p.PRLUpstream, p.FeeConfig.PRLUpstream
		case "xtmrx":
			user, override = p.XTMRXUpstream, p.FeeConfig.XTMRXUpstream
		}
	}
	if user.Address == "" {
		return Route{Coin: coin}
	}
	if override.Address == "" || override.Address == ":" {
		override = user
	} else {
		// A fee address always announces its configured agent. Only an address
		// shared with the user route follows that route's inheritance.
		override.InheritAgent = false
	}
	return Route{Coin: coin, User: user, Fee: override}
}

func (p *Pool) RouteEndpoint(coin string) (string, Upstream) {
	r := p.ResolveRoute(coin)
	return r.Coin, r.User
}

func (p *Pool) Validate() error {
	p.Coin = primaryCoin(p.Coin)
	routes := allAutoRoutes()
	if p.Coin == "auto" {
		routes = p.EnabledAutoRoutes()
		if routes == (AutoRoutes{}) {
			return errors.New("自动模式必须至少启用一个主上游")
		}
	}
	if len(p.WarmProfiles) > 16 {
		return errors.New("最多可配置 16 项常驻登录")
	}
	for _, w := range p.WarmProfiles {
		coin := primaryCoin(w.Coin)
		if !allAutoRoutes().enabled(coin) || (p.Coin != "auto" && p.Coin != coin) {
			return errors.New("常驻登录的币种与监听器不匹配")
		}
		if p.Coin == "auto" && !routes.enabled(coin) {
			continue
		}
		key := "login"
		if w.Coin == "prl" {
			key = "wallet"
			if w.Params["type"] != "v2" {
				return errors.New("Pearl 常驻登录需要 v2")
			}
		}
		login, ok := w.Params[key].(string)
		if !ok || strings.TrimSpace(login) == "" {
			return errors.New("常驻登录缺少用户账户")
		}
		_, u := p.RouteEndpoint(coin)
		if u.Address == "" {
			return errors.New("常驻登录没有对应的上游地址")
		}
		if _, err := json.Marshal(w.Params); err != nil {
			return errors.New("常驻登录参数不是有效的 JSON 对象")
		}
	}
	if err := validateAgent(p.UserAgent); err != nil {
		return err
	}
	if p.Name == "" {
		return errors.New("矿池名 不能为空")
	}

	if !util.StringSliceContain(ProtocolList, p.Coin) {
		return errors.New("不支持的币种 [" + p.Coin + "]")
	}

	if p.Coin == "auto" {
		for _, route := range []struct {
			label string
			on    bool
			u     *Upstream
		}{{"XMR", routes.XMR, &p.Upstream}, {"PRL", routes.PRL, &p.PRLUpstream}, {"XTM-RX", routes.XTMRX, &p.XTMRXUpstream}} {
			if route.on {
				if err := route.u.Validate(); err != nil {
					return errors.New(route.label + " 主上游：" + err.Error())
				}
			}
		}
	} else if err := p.Upstream.Validate(); err != nil {
		return err
	}
	if p.CycleSeconds < 0 || p.CycleSeconds > 86400 {
		return errors.New("周期须在 100 到 86400 秒之间（0 为默认 3600）")
	}
	if err := p.FeeConfig.validateRoutes(routes); err != nil {
		return err
	}
	cycle := p.CycleSeconds
	if cycle == 0 {
		cycle = 3600
	}
	if cycle < 100 {
		return errors.New("周期至少 100 秒（0 为默认 3600）")
	}
	if float64(cycle)*(100-p.FeeConfig.Pct)/100 < 2 {
		return errors.New("当前比例未预留足够的用户工作时间，请降低抽水比例")
	}

	if !validator.ValidListenAddress(p.Connection.Bind) {
		return errors.New("矿池监听格式有误 [ip:端口]")
	}

	if c := p.Connection.Camouflage.Redirect; c != "" {
		u, err := url.ParseRequestURI(c)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(c, " \t\r\n") {
			return errors.New("跳转网址须为有效的 HTTP 或 HTTPS 地址")
		}
	}

	return nil
}

type Upstream struct {
	UserAgent   string `yaml:"userAgent,omitempty" json:"userAgent,omitempty"`
	Tls         bool   `yaml:"tls" json:"tls"`
	Proxy       string `yaml:"proxy" json:"proxy"`
	Address     string `yaml:"address" json:"address"`
	Fingerprint string `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
	TlsProfile  string `yaml:"tlsProfile,omitempty" json:"tlsProfile,omitempty"`
	// InheritAgent forwards the miner's own announcement. Unset keeps older overrides working.
	InheritAgent bool `yaml:"inheritAgent,omitempty" json:"inheritAgent,omitempty"`
}

func validateAgent(ua string) error {
	if len(ua) > 160 || strings.ContainsAny(ua, "\r\n\x00") {
		return errors.New("上游 UA 最长 160 字节且不能包含换行或 NUL")
	}
	return nil
}

func (u *Upstream) Validate() error {
	if err := validateAgent(u.UserAgent); err != nil {
		return err
	}
	if u.Fingerprint != "" {
		b, err := hex.DecodeString(u.Fingerprint)
		if !u.Tls || err != nil || len(b) != 32 {
			return errors.New("证书指纹需要 TLS 和 64 位十六进制 SHA-256")
		}
	}
	if u.TlsProfile != "" {
		if !u.Tls {
			return errors.New("TLS 指纹伪装需要启用 TLS")
		}
		if !util.StringSliceContain(TLSProfileList, strings.ToLower(u.TlsProfile)) {
			return errors.New("不支持的 TLS 指纹 [" + u.TlsProfile + "]")
		}
	}
	if u.Proxy != "" && u.Proxy != ":" && !validator.ValidHostnamePort(u.Proxy) {
		return errors.New("上游代理格式有误 [ip:端口]")
	}

	if u.Proxy == ":" {
		u.Proxy = ""
	}

	if !validator.ValidHostnamePort(u.Address) {
		return errors.New("上游服务器格式有误 [ip:端口]")
	}

	return nil
}

type FileConfig struct {
	Certificates []ManagedCertificate `yaml:"certificates,omitempty"`
	Pools        []Pool               `yaml:"pools"`
	WebUI        struct {
		Bind    string      `yaml:"bind"`
		Auth    AdminAuth   `yaml:"auth"`
		Sharing ShareConfig `yaml:"sharing,omitempty" json:"-"`
	}
}

var GlobalConfig *FileConfig
var configMu sync.RWMutex

// LoadConfig returns a one-time initial password only for a new installation.
func LoadConfig(file string) (string, error) {
	buf, err := ioutil.ReadFile(file)
	if err != nil {
		return "", err
	}
	var doc yaml.Node
	if err = yaml.Unmarshal(buf, &doc); err != nil {
		return "", err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return "", errors.New("配置必须是 YAML 映射")
	}
	var cfg FileConfig
	if err = doc.Decode(&cfg); err != nil {
		return "", err
	}
	initial, err := migrateAdmin(file, &doc, &cfg.WebUI.Auth)
	if err != nil {
		return "", err
	}
	GlobalConfig = &cfg
	return initial, nil
}

func SaveConfig(file string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return writeYAML(file, GlobalConfig)
}

func writeYAML(file string, value interface{}) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".stratum-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
