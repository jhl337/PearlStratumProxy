package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSharePoolLifecycle(t *testing.T) {
	old, path := GlobalConfig, ConfigFile
	t.Cleanup(func() { GlobalConfig, ConfigFile = old, path })
	p := Pool{Name: "one"}
	file := filepath.Join(t.TempDir(), "case.yml")
	GlobalConfig, ConfigFile = &FileConfig{Pools: []Pool{p}}, file
	pick := SharePage{Name: "one link", Pool: p.Name}
	if _, err := SaveShare(pick); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveShare(SharePage{Name: "all link"}); err != nil {
		t.Fatal(err)
	}
	links, _ := ShareManagerData()
	one, all := strings.TrimPrefix(links[0].Path, "/s/"), strings.TrimPrefix(links[1].Path, "/s/")
	pick = links[0].SharePage
	p.Coin = "prl"
	if err := UpdatePool(p); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(file); err != nil {
		t.Fatal(err)
	}
	if _, ok := ResolveShare(one); !ok {
		t.Fatal("lost single-pool link after pool edit or restart")
	}
	ConfigFile = filepath.Join(t.TempDir(), "missing-dir", "case.yml")
	pick.ShowFees = true
	if _, err := SaveShare(pick); err == nil {
		t.Fatal("unexpectedly wrote to missing directory")
	}
	if page, ok := ResolveShare(one); !ok || page.ShowFees {
		t.Fatal("failed write altered live permissions")
	}
	ConfigFile = file
	if err := RemovePool(p.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveShare(pick); err == nil {
		t.Fatal("reactivated missing pool")
	}
	if err := AddPool(p); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(file); err != nil {
		t.Fatal(err)
	}
	if _, ok := ResolveShare(one); ok {
		t.Fatal("name reuse reactivated revoked link")
	}
	if _, ok := ResolveShare(all); !ok {
		t.Fatal("all-pools link was revoked")
	}
}
