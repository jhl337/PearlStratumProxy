package webui

import (
	"net/http"
	"strings"

	"github.com/kataras/iris/v12"
	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/webui/api"
	"sync"
)

// Before login only the login page and the public share board may load assets.
// Anything else under /assets needs an admin session, so an unauthenticated
// probe cannot fetch the console scripts by their known paths.
func publicAsset(file string) bool {
	switch file {
	case "css/workspace.css", "css/dashboard.css", "css/shares.css", "css/login.css", "js/login.js", "js/share-view.js",
		"plugins/fontawesome-free/css/all.min.css":
		return true
	}
	return strings.HasPrefix(file, "plugins/fontawesome-free/webfonts/")
}

func newWebApp() *iris.Application {
	app := iris.New()
	sessions := newSessions()
	app.Handle(iris.MethodGet, "/assets/{file:path}", func(ctx *context.Context) {
		if !publicAsset(ctx.Params().Get("file")) && !sessions.authed(ctx) {
			ctx.StopWithStatus(http.StatusNotFound)
			return
		}
		ctx.Next()
	}, iris.FileServer(http.FS(assets), iris.DirOptions{Compress: true}))
	app.Use(guardOrigin)
	app.Get("/login", sessions.loginPage)
	app.Post("/login", sessions.login)
	app.Post("/logout", sessions.logout)
	app.Get("/s/{token:string}", sharedOverview("public_page"))
	app.Get("/s/{token:string}/live", sharedOverview("public_live"))
	app.Use(sessions.require)
	app.Get("/api/v1/session", sessionInfo)
	app.Handle(iris.MethodGet, "/", func(context *context.Context) { context.Redirect("/dashboard", 302) })

	app.Handle(iris.MethodGet, "/dashboard", pageDashboard)
	app.Get("/api/v1/dashboard", dashboardSnapshot)
	app.Get("/api/v1/search/pools", searchPools)
	app.Get("/shares", pageShares)
	app.Post("/shares/create", saveShare)
	app.Post("/shares/{id:string}/save", saveShare)
	app.Post("/shares/{id:string}/delete", deleteShare)

	app.Handle(iris.MethodGet, "/pool", pagePoolManger)
	app.Handle(iris.MethodGet, "/pool/create", pagePoolAdd)
	app.Get("/pool/edit", pagePoolEdit)
	app.Handle(iris.MethodGet, "/pool/edit/{name:string}", pagePoolEdit)
	app.Get("/pool/worker", pageWorkerList)
	app.Handle(iris.MethodGet, "/pool/worker/{name:string}", pageWorkerList)

	app.Handle(iris.MethodGet, "/cfg/edit", pageCfgEdit)
	app.Get("/certificates", pageCertificates)
	app.Get("/api/v1/certificates", listCertificates)
	app.Get("/api/v1/certificates/{id:string}/public", exportCertificate)
	// Serialize listener and certificate changes across config and runtime updates.
	var poolChanges sync.Mutex
	serial := func(ctx *context.Context) { poolChanges.Lock(); defer poolChanges.Unlock(); ctx.Next() }
	app.Post("/api/v1/certificates/{action:string}", serial, changeCertificate)

	/**
	API
	*/
	app.Handle(iris.MethodPost, "/api/v1/pool/create", serial, api.PoolCreate)
	app.Handle(iris.MethodPost, "/api/v1/pool/edit", serial, api.PoolEdit)
	app.Handle(iris.MethodPost, "/api/v1/pool/delete/{name:string}", serial, api.PoolDelete)
	app.Handle(iris.MethodPost, "/api/v1/pool/power/{action:string}/{name:string}", api.PoolPower)

	app.Handle(iris.MethodPost, "/api/v1/cfg/auth", sessions.updateAuth)

	return app
}

func StartWebServer() error {
	return newWebApp().Listen(config.GlobalConfig.WebUI.Bind, iris.WithConfiguration(iris.Configuration{
		LogLevel:          "info",
		DisableStartupLog: true,
	}))
}
