package webui

import (
	"github.com/kataras/iris/v12/context"
	"net/http"
	"stratumproxy/connection"
	"stratumproxy/internal/console"
)

// pageWorkerList /pool/worker/{name}
func pageWorkerList(ctx *context.Context) {
	pool, ok := connection.PoolServers.Load(pagePoolName(ctx))
	if !ok {
		ctx.StatusCode(http.StatusNotFound)
		page := page{
			Pages:  []string{"layout/base", "page/code_404"},
			Writer: ctx.ResponseWriter(),
			Data:   nil,
		}

		err := page.Build()
		if err != nil {
			console.Admin.Errorf("矿机列表的 404 页渲染失败：%v", err)
			return
		}
		return
	}

	type dataWorkerList struct {
		PoolServer *connection.PoolServer
	}

	data := dataWorkerList{
		PoolServer: pool.(*connection.PoolServer),
	}

	page := page{
		Pages:  []string{"layout/base", "page/pool_worker_list"},
		Writer: ctx.ResponseWriter(),
		Data:   data,
	}

	err := page.Build()
	if err != nil {
		console.Admin.Errorf("矿机列表渲染失败：%v", err)
		return
	}
}
