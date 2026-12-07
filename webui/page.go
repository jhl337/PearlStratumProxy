package webui

import (
	"html/template"
	"io"
	"net/url"
	"strings"

	"github.com/Masterminds/sprig/v3"
	"github.com/kataras/iris/v12/context"
)

// Keep ordinary pool bookmarks stable. Some valid names (e.g. XMR/PRL)
// cannot survive URL path normalization as one router segment.
func poolPageURL(view, name string) string {
	base := "/pool/" + view
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\%") {
		return base + "?name=" + url.QueryEscape(name)
	}
	return base + "/" + url.PathEscape(name)
}

func pagePoolName(ctx *context.Context) string {
	if name := ctx.Params().Get("name"); name != "" {
		return name
	}
	return ctx.URLParam("name")
}

type page struct {
	Pages  []string
	Data   interface{}
	Writer io.Writer
}

func (p *page) Build() error {
	var pages []string
	pages = append(pages, "template/root.gohtml")
	for _, s := range p.Pages {
		pages = append(pages, "template/"+s+".gohtml")
	}

	ts, err := template.New("root").Funcs(sprig.FuncMap()).Funcs(funcMap).ParseFS(pageTemplate, pages...)
	if err != nil {
		return err
	}

	err = ts.Execute(p.Writer, p.Data)
	if err != nil {
		return err
	}

	return nil
}
