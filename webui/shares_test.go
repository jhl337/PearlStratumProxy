package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"stratumproxy/config"
	"stratumproxy/connection"
)

func TestSharedPages(t *testing.T) {
	old, path := config.GlobalConfig, config.ConfigFile
	t.Cleanup(func() { config.GlobalConfig, config.ConfigFile = old, path })
	cfg := &config.FileConfig{}
	cfg.WebUI.Auth.PasswordHash, _ = config.HashPassword("share-admin")
	config.GlobalConfig, config.ConfigFile = cfg, filepath.Join(t.TempDir(), "share.yml")
	for i, name := range []string{"Pool-A", "Pool-B"} {
		p := config.Pool{Name: name, Coin: "xmr", Upstream: config.Upstream{Address: "private-host:3444"}, FeeConfig: config.FeeState{Pct: 7.25, Wallet: "private-wallet", Password: "private-password"}}
		cfg.Pools = append(cfg.Pools, p)
		connection.PoolServers.Store(name, &connection.PoolServer{Config: &p, WalletMinerDB: &sync.Map{}, GlobalShareStats: int64(100 + i), UserFeeShare: 13})
		defer connection.PoolServers.Delete(name)
	}
	app := newWebApp()
	if err := app.Build(); err != nil {
		t.Fatal(err)
	}
	req := func(method, path string, form url.Values, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	login := req("POST", "/login", url.Values{"password": {"share-admin"}}, nil, 303)
	admin := login.Result().Cookies()[0]
	narrow := url.Values{"name": {"甲方看板"}, "scope": {"pool:Pool-A"}, "enabled": {"on"}}
	wide := url.Values{"name": {"全部看板"}, "scope": {"all"}, "showFees": {"on"}, "enabled": {"on"}}
	req("POST", "/shares/create", narrow, nil, 303)
	req("POST", "/shares/create", url.Values{"name": {"missing scope"}}, admin, 400)
	req("POST", "/shares/create", url.Values{"name": {"missing pool"}, "scope": {"pool:does-not-exist"}}, admin, 400)
	r1 := req("POST", "/shares/create", narrow, admin, 303)
	req("POST", "/shares/create", wide, admin, 303)
	manager := req("GET", "/shares", nil, admin, 200).Body.String()
	links := regexp.MustCompile(`href="(/s/[^"/]+)"`).FindAllStringSubmatch(manager, -1)
	if len(links) != 2 {
		t.Fatalf("expected two copyable links in share manager; got %d", len(links))
	}
	a, b := links[0][1], links[1][1]
	base := "/shares/" + strings.TrimPrefix(r1.Header().Get("Location"), "/shares#share-")
	guest := &http.Cookie{Name: sessionCookie, Value: strings.TrimPrefix(a, "/s/")}
	if req("GET", "/shares", nil, guest, 303).Header().Get("Location") != "/login" {
		t.Fatal("manager available without admin login")
	}
	req("GET", "/api/v1/dashboard", nil, guest, 401)
	req("POST", "/api/v1/pool/power/stop/Pool-A", nil, guest, 401)
	req("POST", base+"/save", wide, guest, 303)
	req("POST", base+"/delete", nil, guest, 303)

	check := func(path string, all, fees bool) {
		t.Helper()
		for _, suffix := range []string{"", "/live"} {
			w := req("GET", path+suffix+"?showFees=on&scope=all", nil, nil, 200)
			body := w.Body.String()
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || len(w.Result().Cookies()) != 0 {
				t.Fatal("public response headers")
			}
			if strings.Contains(body, "<!doctype") != (suffix == "") || !strings.Contains(body, "Pool-A") || strings.Contains(body, "Pool-B") != all || strings.Contains(body, ">201</strong>") != all {
				t.Fatal("incorrect public scope or summary", suffix)
			}
			for _, s := range []string{"抽水", "7.25%", "13.000%", "public-fees"} {
				if strings.Contains(body, s) != fees {
					t.Fatalf("unexpected visibility of %q on %s", s, suffix)
				}
			}
			for _, s := range []string{"private-host", "private-wallet", "private-password", "/cfg/edit", "/pool/edit", "/api/v1/", "/workspace.js", "<form", cfg.WebUI.Sharing.Key} {
				if strings.Contains(body, s) {
					t.Fatal("private value or control in public response", suffix)
				}
			}
		}
	}
	check(a, false, false)
	check(b, true, true)
	req("GET", "/s/invalid/live", nil, nil, 404)
	last := "X"
	if strings.HasSuffix(a, last) {
		last = "Y"
	}
	req("GET", a[:len(a)-1]+last, nil, nil, 404)
	req("POST", base+"/save", wide, admin, 303)
	check(a, true, true)
	req("POST", base+"/save", narrow, admin, 303)
	check(a, false, false)
	check(b, true, true)
	narrow.Del("enabled")
	req("POST", base+"/save", narrow, admin, 303)
	for _, suffix := range []string{"", "/live"} {
		req("GET", a+suffix, nil, nil, 404)
	}
	narrow.Set("enabled", "on")
	req("POST", base+"/save", narrow, admin, 303)
	check(a, false, false)
	req("POST", base+"/delete", nil, admin, 303)
	for _, suffix := range []string{"", "/live"} {
		req("GET", a+suffix, nil, nil, 404)
	}
	check(b, true, true)
}
