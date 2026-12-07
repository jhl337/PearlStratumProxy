package webui

import (
	"github.com/kataras/iris/v12/context"
	"stratumproxy/internal/console"
	"time"
)

func pagePoolManger(ctx *context.Context) {
	page := page{
		Pages:  []string{"layout/base", "page/pool_manager"},
		Writer: ctx.ResponseWriter(),
		Data:   readDashboard(time.Now()),
	}

	err := page.Build()
	if err != nil {
		console.Admin.Errorf("矿池管理页渲染失败：%v", err)
		return
	}
}
