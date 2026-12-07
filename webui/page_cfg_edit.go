package webui

import (
	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/internal/console"
)

func pageCfgEdit(context *context.Context) {
	page := page{
		Pages:  []string{"layout/base", "page/cfg_edit"},
		Writer: context.ResponseWriter(),
		Data:   config.CurrentAdmin().TokenTTLMinutes,
	}

	err := page.Build()
	if err != nil {
		console.Admin.Errorf("后台设置页渲染失败：%v", err)
		return
	}
}
