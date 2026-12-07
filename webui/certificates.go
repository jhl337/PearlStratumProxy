package webui

import (
	"encoding/json"
	"net/http"

	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/webui/api"
)

func pageCertificates(ctx *context.Context) {
	p := page{Pages: []string{"layout/base", "page/certificates"}, Writer: ctx.ResponseWriter(), Data: config.CertificateList()}
	if err := p.Build(); err != nil {
		ctx.StopWithStatus(500)
	}
}

func listCertificates(ctx *context.Context) {
	list := config.CertificateList()
	if list == nil {
		list = []config.CertificateInfo{}
	}
	_, _ = ctx.JSON(list)
}

func exportCertificate(ctx *context.Context) {
	id := ctx.Params().Get("id")
	chain, ok := config.PublicCertificate(id)
	if !ok {
		ctx.StopWithStatus(404)
		return
	}
	ctx.Header("Content-Disposition", `attachment; filename="listener-`+id[:12]+`.pem"`)
	ctx.ContentType("application/x-pem-file")
	_, _ = ctx.Write(chain)
}

func changeCertificate(ctx *context.Context) {
	var req struct {
		ID, Name, Hosts, Cert, Key string
		Days                       int
	}
	body := http.MaxBytesReader(ctx.ResponseWriter(), ctx.Request().Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		ctx.StatusCode(400)
		_, _ = ctx.JSON(api.ResponseAPI{Msg: "请求无效或证书文件过大"})
		return
	}
	var err error
	var msg string
	switch ctx.Params().Get("action") {
	case "generate":
		err = config.GenerateCertificate(req.Name, req.Hosts, req.Days)
		msg = "监听证书已生成"
	case "import":
		err = config.ImportCertificate(req.Name, []byte(req.Cert), []byte(req.Key))
		msg = "证书已导入"
	case "rename":
		err = config.RenameCertificate(req.ID, req.Name)
		msg = "名称已更新"
	case "delete":
		err = config.DeleteCertificate(req.ID)
		msg = "证书已删除"
	default:
		ctx.StopWithStatus(404)
		return
	}
	if err != nil {
		_, _ = ctx.JSON(api.ResponseAPI{Msg: err.Error()})
		return
	}
	_, _ = ctx.JSON(api.ResponseAPI{Result: true, Msg: msg})
}
