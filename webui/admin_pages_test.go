package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"stratumproxy/config"
	"stratumproxy/connection"
)

func TestAdminPages(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()
	cfg := &config.FileConfig{}
	cfg.WebUI.Auth.PasswordHash, _ = config.HashPassword("test-pw")
	config.GlobalConfig = cfg
	p := &config.Pool{Name: "fee-page-test", Coin: "xmr", FeeConfig: config.FeeState{Pct: 1, PasswordMode: "fixed", Password: "private-test-value"}}
	connection.PoolServers.Store(p.Name, &connection.PoolServer{Config: p, WalletMinerDB: &sync.Map{}, GlobalShareStats: 12, UserFeeShare: 3, RejectedShares: 2, UnconfirmedShares: 1})
	defer connection.PoolServers.Delete(p.Name)
	app := newWebApp()
	if err := app.Build(); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"password": {"test-pw"}}.Encode()))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logged := httptest.NewRecorder()
	app.ServeHTTP(logged, login)
	if logged.Code != http.StatusSeeOther || len(logged.Result().Cookies()) != 1 {
		t.Fatalf("login status: %d", logged.Code)
	}
	get := func(path string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if auth {
			r.AddCookie(logged.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	for _, auth := range []bool{false, true} {
		if r := get("/fees", auth); r.Code != http.StatusNotFound {
			t.Fatalf("removed route /fees (auth=%t): got %d", auth, r.Code)
		}
	}
	if r := get("/dashboard", false); r.Code != http.StatusSeeOther || r.Header().Get("Location") != "/login" {
		t.Fatal("dashboard auth", r.Code)
	}
	if r := get("/api/v1/dashboard", false); r.Code != http.StatusUnauthorized {
		t.Fatal("snapshot auth", r.Code)
	}
	if r := get("/api/v1/dashboard", true); r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r.Body.String(), "12 / 2 / 1") || !strings.Contains(r.Body.String(), "暂无数据") || strings.Contains(r.Body.String(), "private-test-value") || strings.Contains(r.Body.String(), "<html") {
		t.Fatal("invalid dashboard fragment", r.Code)
	}
	if r := get("/pool/worker/missing-pool", true); r.Code != http.StatusNotFound || !strings.Contains(r.Body.String(), "找不到此页") {
		t.Fatal("missing worker list", r.Code)
	}
	assetsUsed := regexp.MustCompile(`(?:href|src)="/(assets/[^"#?]+)"`)
	for _, path := range []string{"/login", "/certificates", "/dashboard", "/pool", "/pool/create", "/pool/edit/" + p.Name, "/pool/worker/" + p.Name, "/cfg/edit"} {
		r := get(path, path != "/login")
		html := r.Body.String()
		if r.Code != 200 || strings.Contains(html, `href="/fees"`) || !strings.Contains(html, "</html>") || strings.Contains(html, "private-test-value") {
			t.Fatalf("unexpected admin page: %s (%d)", path, r.Code)
		}
		if path == "/dashboard" && (!strings.Contains(html, "2 拒绝 · 1 未确认") || !strings.Contains(html, "12 / 2 / 1") || !strings.Contains(html, "25% / 3")) {
			t.Fatal("dashboard lost the pool receipts or the actual accepted fee share")
		}
		for _, m := range assetsUsed.FindAllStringSubmatch(html, -1) {
			if f, err := assets.Open(m[1]); err != nil {
				t.Errorf("%s missing embedded resource %s", path, m[1])
			} else {
				f.Close()
			}
		}
	}
	if get("/api/v1/certificates", false).Code != 401 || get("/api/v1/certificates/invalid/public", false).Code != 401 || get("/certificates", false).Code != 303 {
		t.Fatal("certificate library is not session protected")
	}
}
