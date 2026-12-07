package config

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"

	"golang.org/x/crypto/argon2"
	"gopkg.in/yaml.v3"
)

type AdminAuth struct {
	PasswordHash    string `yaml:"passwordHash" json:"-"`
	TokenTTLMinutes int    `yaml:"tokenTTLMinutes"`
}

const hashPrefix = "$argon2id$v=19$m=65536,t=3,p=1$"
const MaxTokenMinutes = 5256000 // ten years; zero has no server-side deadline

func (a AdminAuth) ValidTTL() bool {
	return a.TokenTTLMinutes >= 0 && a.TokenTTLMinutes <= MaxTokenMinutes
}

func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("密码不能为空")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt, 3, 64*1024, 1, 32)
	return hashPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(hash), nil
}

func (a AdminAuth) parts() ([]byte, []byte, bool) {
	if !strings.HasPrefix(a.PasswordHash, hashPrefix) {
		return nil, nil, false
	}
	p := strings.Split(strings.TrimPrefix(a.PasswordHash, hashPrefix), "$")
	if len(p) != 2 {
		return nil, nil, false
	}
	s, e := base64.RawStdEncoding.Strict().DecodeString(p[0])
	h, e2 := base64.RawStdEncoding.Strict().DecodeString(p[1])
	return s, h, e == nil && e2 == nil && len(s) == 16 && len(h) == 32
}

func (a AdminAuth) Matches(password string) bool {
	s, h, ok := a.parts()
	return ok && password != "" && subtle.ConstantTimeCompare(h, argon2.IDKey([]byte(password), s, 3, 64*1024, 1, 32)) == 1
}

func mappingValue(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

func migrateAdmin(file string, doc *yaml.Node, auth *AdminAuth) (string, error) {
	if !auth.ValidTTL() {
		return "", errors.New("tokenTTLMinutes 超出范围")
	}
	// Replace only webui.auth; preserve other settings (including unknown keys) on upgrade.
	// The tags matter: field names must not be relied on to match the legacy keys.
	node := mappingValue(mappingValue(doc.Content[0], "webui"), "auth")
	var old struct {
		Username *string `yaml:"username"`
		Passwd   *string `yaml:"passwd"`
	}
	if err := node.Decode(&old); err != nil {
		return "", err
	}
	initial := ""
	if auth.PasswordHash != "" {
		if _, _, ok := auth.parts(); !ok {
			return "", errors.New("webui.auth.passwordHash 格式无效")
		}
		if old.Passwd == nil && old.Username == nil {
			return "", nil
		}
	} else {
		var password string
		if old.Passwd != nil {
			password = *old.Passwd
		}
		if password == "" {
			var buf [18]byte
			if _, err := rand.Read(buf[:]); err != nil {
				return "", err
			}
			initial = base64.RawURLEncoding.EncodeToString(buf[:])
			password = initial
		}
		h, err := HashPassword(password)
		if err != nil {
			return "", err
		}
		auth.PasswordHash = h
	}
	if err := node.Encode(auth); err != nil {
		return "", err
	}
	if err := writeYAML(file, doc); err != nil {
		return "", err
	}
	return initial, nil
}

func CurrentAdmin() AdminAuth {
	configMu.RLock()
	defer configMu.RUnlock()
	return GlobalConfig.WebUI.Auth
}

func SaveAdmin(a AdminAuth) error {
	configMu.Lock()
	defer configMu.Unlock()
	next := *GlobalConfig
	next.WebUI.Auth = a
	if err := writeYAML(ConfigFile, &next); err != nil {
		return err
	}
	GlobalConfig.WebUI.Auth = a
	return nil
}

func PoolCount() int { configMu.RLock(); defer configMu.RUnlock(); return len(GlobalConfig.Pools) }

func AddPool(p Pool) error    { return savePool(p, false) }
func UpdatePool(p Pool) error { return savePool(p, true) }

// Editing replaces the existing config in place so its share links stay valid.
func savePool(p Pool, replace bool) error {
	configMu.Lock()
	defer configMu.Unlock()
	if id := p.Connection.Tls.CertificateID; id != "" && certificateIndex(id) < 0 {
		return errors.New("所选监听证书不存在")
	}
	next := *GlobalConfig
	next.Pools = append([]Pool(nil), next.Pools...)
	idx := -1
	for i, old := range next.Pools {
		if old.Name == p.Name {
			idx = i
			break
		}
	}
	switch {
	case replace && idx < 0:
		return errors.New("矿池不存在")
	case !replace && idx >= 0:
		return errors.New("已有相同名字的矿池存在！")
	case replace:
		next.Pools[idx] = p
	default:
		next.Pools = append(next.Pools, p)
	}
	if err := writeYAML(ConfigFile, &next); err != nil {
		return err
	}
	GlobalConfig.Pools = next.Pools
	return nil
}

func RemovePool(name string) error {
	configMu.Lock()
	defer configMu.Unlock()
	for i, p := range GlobalConfig.Pools {
		if p.Name == name {
			next := *GlobalConfig
			next.Pools = append(append([]Pool{}, next.Pools[:i]...), next.Pools[i+1:]...)
			// Recreating a pool with the same name must not reactivate old links.
			pages := append([]SharePage(nil), next.WebUI.Sharing.Pages...)
			for j := range pages {
				if pages[j].Pool == name {
					pages[j].Enabled = false
				}
			}
			next.WebUI.Sharing.Pages = pages
			if err := writeYAML(ConfigFile, &next); err != nil {
				return err
			}
			GlobalConfig.Pools = next.Pools
			GlobalConfig.WebUI.Sharing = next.WebUI.Sharing
			break
		}
	}
	return nil
}
