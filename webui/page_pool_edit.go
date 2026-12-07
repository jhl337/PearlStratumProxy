package webui

import (
	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/connection"
	"stratumproxy/internal/console"
)

func pagePoolEdit(ctx *context.Context) {
	type dataPoolEdit struct {
		Icon    string
		Title   string
		Action  string
		PoolCfg config.Pool
	}

	pool, ok := connection.PoolServers.Load(pagePoolName(ctx))
	if !ok {
		ctx.Redirect("/pool/create", 302)
		return
	}

	public := *pool.(*connection.PoolServer).Config
	public.FeeConfig.Password = ""
	public.WarmProfiles = nil
	var page = page{
		Pages:  []string{"layout/base", "page/pool_form"},
		Writer: ctx.ResponseWriter(),
		Data: &dataPoolEdit{
			Icon:    "fa-pencil",
			Title:   " 修改矿池",
			Action:  "edit",
			PoolCfg: public,
		},
	}

	err := page.Build()
	if err != nil {
		console.Admin.Errorf("编辑矿池页渲染失败：%v", err)
		return
	}
}
