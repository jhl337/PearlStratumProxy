package config

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
)

// The signing key lets an administrator copy the same URL again after a restart.
// A public URL carries only its page ID and MAC, never the signing key or permissions.
type ShareConfig struct {
	Key   string      `yaml:"key,omitempty" json:"-"`
	Pages []SharePage `yaml:"pages,omitempty"`
}

type SharePage struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Pool     string `yaml:"pool,omitempty"` // Empty explicitly selects all pools.
	Enabled  bool   `yaml:"enabled"`
	ShowFees bool   `yaml:"showFees,omitempty"`
}

type ShareLink struct {
	SharePage
	Path string
}

func randomShareString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func shareToken(key, id string) string {
	b, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(b) != 32 || len(id) != 22 {
		return ""
	}
	m := hmac.New(sha256.New, b)
	m.Write([]byte("share/v1/" + id))
	return id + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func ShareManagerData() ([]ShareLink, []string) {
	configMu.RLock()
	defer configMu.RUnlock()
	sharing := GlobalConfig.WebUI.Sharing
	var links []ShareLink
	for _, p := range sharing.Pages {
		link := ShareLink{SharePage: p}
		if t := shareToken(sharing.Key, p.ID); t != "" {
			link.Path = "/s/" + t
		}
		links = append(links, link)
	}
	var pools []string
	for _, p := range GlobalConfig.Pools {
		pools = append(pools, p.Name)
	}
	sort.Strings(pools)
	return links, pools
}

func ResolveShare(token string) (SharePage, bool) {
	if len(token) != 66 || token[22] != '.' {
		return SharePage{}, false
	}
	configMu.RLock()
	defer configMu.RUnlock()
	s := GlobalConfig.WebUI.Sharing
	id := token[:22]
	if !hmac.Equal([]byte(token), []byte(shareToken(s.Key, id))) {
		return SharePage{}, false
	}
	for _, p := range s.Pages {
		if p.ID == id && p.Enabled {
			return p, true
		}
	}
	return SharePage{}, false
}

var ErrShareNotFound = errors.New("只读分享不存在")

// Empty ID creates a page. Mutations are applied in memory only after atomic persistence.
func SaveShare(p SharePage) (string, error) {
	p.Name = strings.TrimSpace(p.Name)
	if !nameOK(p.Name) {
		return "", errors.New("页面名称须为 1–64 个字符，且不能包含控制字符")
	}
	configMu.Lock()
	defer configMu.Unlock()
	next := GlobalConfig.WebUI.Sharing
	list := append([]SharePage(nil), next.Pages...)
	idx := -1
	if p.ID != "" {
		for i, old := range list {
			if old.ID == p.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return "", ErrShareNotFound
		}
	}
	if p.Pool != "" && (idx < 0 || p.Enabled || list[idx].Pool != p.Pool) {
		found := false
		for _, pool := range GlobalConfig.Pools {
			if pool.Name == p.Pool {
				found = true
				break
			}
		}
		if !found {
			return "", errors.New("所选矿池不存在")
		}
	}
	if idx < 0 {
		if len(list) >= 128 {
			return "", errors.New("最多可创建 128 个只读页面")
		}
		var err error
		if next.Key == "" {
			next.Key, err = randomShareString(32)
			if err != nil {
				return "", err
			}
		}
		p.ID, err = randomShareString(16)
		if err != nil {
			return "", err
		}
		p.Enabled = true
		list = append(list, p)
	} else {
		list[idx] = p
	}
	if shareToken(next.Key, p.ID) == "" {
		return "", errors.New("只读分享密钥无效")
	}
	next.Pages = list
	return p.ID, writeShares(next)
}

func DeleteShare(id string) error {
	configMu.Lock()
	defer configMu.Unlock()
	next := GlobalConfig.WebUI.Sharing
	for i, p := range next.Pages {
		if p.ID == id {
			next.Pages = append(append([]SharePage(nil), next.Pages[:i]...), next.Pages[i+1:]...)
			return writeShares(next)
		}
	}
	return ErrShareNotFound
}

func writeShares(s ShareConfig) error { // configMu held
	next := *GlobalConfig
	next.WebUI.Sharing = s
	if err := writeYAML(ConfigFile, &next); err != nil {
		return err
	}
	GlobalConfig.WebUI.Sharing = s
	return nil
}
