package webui

import (
	"html/template"
	"net/http"
	"time"

	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/webui/api"
)

var loginTemplate = template.Must(template.ParseFS(pageTemplate, "template/login.gohtml"))

func renderLogin(ctx *context.Context, status int, message string) {
	ctx.ContentType("text/html; charset=utf-8")
	ctx.StatusCode(status)
	_ = loginTemplate.Execute(ctx.ResponseWriter(), struct{ Version, Message string }{config.GitTag, message})
}

func (s *adminSessions) loginPage(ctx *context.Context) {
	s.mu.Lock()
	_, _, ok := s.lookup(ctx.Request())
	s.mu.Unlock()
	if ok {
		ctx.Redirect("/dashboard", http.StatusSeeOther)
		return
	}
	renderLogin(ctx, http.StatusOK, "")
}

func (s *adminSessions) login(ctx *context.Context) {
	r := ctx.Request()
	r.Body = http.MaxBytesReader(ctx.ResponseWriter(), r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		renderLogin(ctx, 400, "登录表单无效。")
		return
	}
	select {
	case s.checks <- struct{}{}:
		defer func() { <-s.checks }()
	default:
		renderLogin(ctx, 429, "登录请求较多，请稍后再试。")
		return
	}
	a := config.CurrentAdmin()
	if !a.Matches(r.PostForm.Get("password")) {
		renderLogin(ctx, 401, "密码不正确，请重新输入。")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a != config.CurrentAdmin() {
		renderLogin(ctx, 401, "设置已更改，请重试。")
		return
	}
	if k, _, ok := s.lookup(r); ok {
		delete(s.entries, k)
	}
	token, err := s.issue(a.TokenTTLMinutes)
	if err != nil {
		renderLogin(ctx, 500, "无法创建登录令牌。")
		return
	}
	age := 0
	if r.PostForm.Get("remember") == "on" {
		age = 34560000
		if a.TokenTTLMinutes > 0 && a.TokenTTLMinutes < age/60 {
			age = a.TokenTTLMinutes * 60
		}
	}
	cookie(ctx, token, age)
	ctx.Redirect("/dashboard", http.StatusSeeOther)
}

func (s *adminSessions) logout(ctx *context.Context) {
	s.mu.Lock()
	k, _, ok := s.lookup(ctx.Request())
	if ok {
		delete(s.entries, k)
	}
	s.mu.Unlock()
	cookie(ctx, "", -1)
	ctx.Redirect("/login", http.StatusSeeOther)
}

func sessionInfo(ctx *context.Context) {
	expires := ctx.Values().Get("admin-expires").(time.Time)
	var remaining int64
	if !expires.IsZero() {
		remaining = time.Until(expires).Milliseconds()
		if remaining < 1 {
			remaining = 1
		}
	}
	_, _ = ctx.JSON(map[string]int64{"remainingMs": remaining})
}

func (s *adminSessions) updateAuth(ctx *context.Context) {
	var req struct {
		Passwd string `json:"passwd"`
		TTL    *int   `json:"tokenTTLMinutes"`
	}
	ctx.Request().Body = http.MaxBytesReader(ctx.ResponseWriter(), ctx.Request().Body, 32<<10)
	reply := func(ok bool, msg string) { _, _ = ctx.JSON(api.ResponseAPI{Result: ok, Msg: msg}) }
	if err := ctx.ReadJSON(&req); err != nil || req.TTL == nil || len(req.Passwd) > 4096 {
		reply(false, "请填写有效的过期时间；新密码不能超过 4096 个字节。")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, ok := s.lookup(ctx.Request()); !ok {
		ctx.StopWithStatus(401)
		return
	}
	a := config.CurrentAdmin()
	a.TokenTTLMinutes = *req.TTL
	if !a.ValidTTL() {
		reply(false, "过期时间须为 0 到 5256000 之间的整数（分钟）。")
		return
	}
	if req.Passwd != "" {
		h, err := config.HashPassword(req.Passwd)
		if err != nil {
			reply(false, "无法保存新密码。")
			return
		}
		a.PasswordHash = h
	}
	if a == config.CurrentAdmin() {
		reply(true, "设置未改变。")
		return
	}
	if err := config.SaveAdmin(a); err != nil {
		reply(false, "无法写入配置文件，原设置仍然有效。")
		return
	}
	s.entries = make(map[[32]byte]sessionEntry)
	cookie(ctx, "", -1)
	reply(true, "设置已保存。")
}
