package webui

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/connection"
	"stratumproxy/internal/console"
)

func pageShares(ctx *context.Context) { renderShares(ctx, http.StatusOK, "") }

func renderShares(ctx *context.Context, status int, message string) {
	links, pools := config.ShareManagerData()
	// Native same-origin form POSTs need their Origin for guardOrigin.
	ctx.Header("Referrer-Policy", "same-origin")
	ctx.ContentType("text/html; charset=utf-8")
	ctx.StatusCode(status)
	p := page{Pages: []string{"layout/base", "page/shares"}, Writer: ctx.ResponseWriter(), Data: struct {
		Links   []config.ShareLink
		Pools   []string
		Message string
	}{links, pools, message}}
	if err := p.Build(); err != nil {
		console.Admin.Errorf("只读分享管理页渲染失败：%v", err)
		ctx.StopWithStatus(500)
	}
}

func shareError(ctx *context.Context, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, config.ErrShareNotFound) {
		status = http.StatusNotFound
	}
	renderShares(ctx, status, err.Error())
}

func saveShare(ctx *context.Context) {
	r := ctx.Request()
	r.Body = http.MaxBytesReader(ctx.ResponseWriter(), r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || len(r.PostForm["scope"]) != 1 {
		renderShares(ctx, 400, "请选择要分享的矿池范围")
		return
	}
	scope := r.PostForm.Get("scope")
	var pool string
	if scope != "all" {
		if !strings.HasPrefix(scope, "pool:") || scope == "pool:" {
			renderShares(ctx, 400, "请选择要分享的矿池范围")
			return
		}
		pool = strings.TrimPrefix(scope, "pool:")
	}
	id, err := config.SaveShare(config.SharePage{ID: ctx.Params().Get("id"), Name: r.PostForm.Get("name"), Pool: pool, ShowFees: r.PostForm.Get("showFees") == "on", Enabled: r.PostForm.Get("enabled") == "on"})
	if err != nil {
		shareError(ctx, err)
		return
	}
	ctx.Redirect("/shares#share-"+id, http.StatusSeeOther)
}

func deleteShare(ctx *context.Context) {
	if err := config.DeleteShare(ctx.Params().Get("id")); err != nil {
		shareError(ctx, err)
		return
	}
	ctx.Redirect("/shares", http.StatusSeeOther)
}

// The public template only receives this projection. Neither the pool config,
// upstream addresses/errors, wallets nor individual workers cross this boundary.
type publicPool struct {
	Name, Coin, Hashrate            string
	Listening                       bool
	Workers, Online, Sampled        int
	Accepted, Rejected, Unconfirmed int64
	Routes                          []publicRoute
	Fees                            *publicFees
}
type publicRoute struct{ Coin, State string }
type publicFees struct {
	Configured, Percent float64
	Accepted            int64
}
type publicData struct {
	Name                       string
	At                         time.Time
	Rows                       []publicPool
	Workers, Online, Listening int
	Accepted                   int64
}

func readPublicData(share config.SharePage, now time.Time) publicData {
	d := publicData{Name: share.Name, At: now}
	add := func(s *connection.PoolServer) {
		p := readDashboardPool(s, now)
		row := publicPool{
			Name: p.Config.Name, Coin: p.Config.Coin, Listening: p.Err == nil,
			Hashrate: p.Hashrate.String(), Workers: p.Workers, Online: p.Online, Sampled: p.Sampled,
			Accepted: p.Accepted, Rejected: p.Rejected, Unconfirmed: p.Unconfirmed,
		}
		for _, r := range p.Upstreams {
			row.Routes = append(row.Routes, publicRoute{r.Coin, r.State})
		}
		if share.ShowFees {
			f := publicFees{Configured: p.Config.FeeConfig.Pct, Accepted: p.FeeAccepted}
			if p.Accepted > 0 {
				f.Percent = 100 * float64(p.FeeAccepted) / float64(p.Accepted)
			}
			row.Fees = &f
		}
		d.Rows = append(d.Rows, row)
		d.Workers += row.Workers
		d.Online += row.Online
		d.Accepted += row.Accepted
		if row.Listening {
			d.Listening++
		}
	}
	if share.Pool != "" {
		if s, ok := connection.PoolServers.Load(share.Pool); ok {
			add(s.(*connection.PoolServer))
		}
	} else {
		connection.PoolServers.Range(func(_, s interface{}) bool { add(s.(*connection.PoolServer)); return true })
		sort.Slice(d.Rows, func(i, j int) bool { return d.Rows[i].Name < d.Rows[j].Name })
	}
	return d
}

var publicTemplate = template.Must(template.New("shared").Funcs(funcMap).ParseFS(pageTemplate, "template/public.gohtml"))

func sharedOverview(view string) context.Handler {
	return func(ctx *context.Context) {
		ctx.Header("Referrer-Policy", "no-referrer")
		ctx.Header("X-Robots-Tag", "noindex, nofollow, noarchive")
		ctx.Header("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		share, ok := config.ResolveShare(ctx.Params().Get("token"))
		if !ok {
			ctx.StopWithText(http.StatusNotFound, "只读链接无效或已停用")
			return
		}
		var b bytes.Buffer
		if err := publicTemplate.ExecuteTemplate(&b, view, readPublicData(share, time.Now())); err != nil {
			console.Admin.Errorf("只读看板渲染失败：%v", err)
			ctx.StopWithStatus(500)
			return
		}
		ctx.ContentType("text/html; charset=utf-8")
		_, _ = ctx.Write(b.Bytes())
	}
}
