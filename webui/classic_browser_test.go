package webui

import (
	"encoding/base64"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	"stratumproxy/connection"
)

// Set STRATUM_UI_SCREENSHOTS to run the browser against just the WebUI. The
// pool rows are fixtures; nothing calls Start or opens a Stratum connection.
func TestClassicUIBrowser(t *testing.T) {
	dir := os.Getenv("STRATUM_UI_SCREENSHOTS")
	if dir == "" {
		t.Skip("set STRATUM_UI_SCREENSHOTS to enable the Edge visual review")
	}
	oldCfg, oldVersion, oldBuild, oldStart := config.GlobalConfig, config.GitTag, config.BuildTime, config.StartTime
	defer func() {
		config.GlobalConfig, config.GitTag, config.BuildTime, config.StartTime = oldCfg, oldVersion, oldBuild, oldStart
	}()
	cfg := &config.FileConfig{}
	hash, err := config.HashPassword("fixture-original")
	if err != nil {
		t.Fatal(err)
	}
	cfg.WebUI.Auth.PasswordHash = hash
	config.GlobalConfig, config.GitTag, config.BuildTime, config.StartTime = cfg, "v2026.12.04-preview", "2026-12-04T06:00:00Z", time.Now().Add(-10105*time.Second)
	main := config.Pool{Name: "01 华东联合池", Coin: "auto", AutoRoutes: &config.AutoRoutes{XMR: true, PRL: true},
		Upstream:      config.Upstream{Address: "xmr.example.test:3333", Tls: true, InheritAgent: true},
		PRLUpstream:   config.Upstream{Address: "prl.example.test:4444", Tls: true, TlsProfile: "chrome", UserAgent: "East/2"},
		XTMRXUpstream: config.Upstream{Address: "reserve.example.test:7009"},
		FeeConfig:     config.FeeState{Pct: 1, Wallet: "fixture-private-wallet", PasswordMode: "fixed", Password: "fixture-private-password"},
		WarmProfiles:  []config.WarmProfile{{Coin: "xmr", Params: map[string]interface{}{"login": "fixture-private-login"}}},
	}
	main.Connection.Bind = "127.0.0.1:7111"
	connection.PoolServers.Store(main.Name, &connection.PoolServer{Config: &main, WalletMinerDB: &sync.Map{}, GlobalShareStats: 2038, UserFeeShare: 21, RejectedShares: 4})
	defer connection.PoolServers.Delete(main.Name)
	reserve := config.Pool{Name: "02 Tari / 备用", Coin: "xtmrx", Upstream: config.Upstream{Address: "tari.example.test:5555", Tls: true}}
	reserve.Connection.Bind = "127.0.0.1:7222"
	if _, err := connection.NewPoolServer(reserve); err != nil {
		t.Fatal(err)
	}
	defer connection.PoolServers.Delete(reserve.Name)
	cfg.Pools = []config.Pool{main, reserve}
	// A fixture share link lets the review confirm the public board carries no branding.
	cfg.WebUI.Sharing = config.ShareConfig{
		Key:   base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		Pages: []config.SharePage{{ID: "classicuishare00000000", Name: "示例看板", Enabled: true}},
	}
	app := newWebApp()
	if err := app.Build(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	defer server.Close()
	cmd := exec.Command("node", filepath.Join("..", "tools", "test_webui.cjs"), "--classic-ui", server.URL, dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
}
