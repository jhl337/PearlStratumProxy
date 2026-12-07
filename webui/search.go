package webui

import (
	"fmt"
	"sort"

	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/connection"
)

type poolSearchHit struct {
	Pool   string `json:"pool"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Terms  string `json:"terms"`
	Href   string `json:"href"`
}

func transportLabel(tls bool) string {
	if tls {
		return "SSL/TLS"
	}
	return "TCP"
}

// Build links from the same registered configurations as the editor, including
// stopped listeners. Never send Config itself (passwords and warm credentials).
func searchPools(ctx *context.Context) {
	var pools []*config.Pool
	connection.PoolServers.Range(func(_, v interface{}) bool {
		pools = append(pools, v.(*connection.PoolServer).Config)
		return true
	})
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })
	hits := make([]poolSearchHit, 0, len(pools)*6)
	for _, p := range pools {
		base := poolPageURL("edit", p.Name)
		coin := coinLabel(p.Coin)
		add := func(title, value, terms, anchor string) {
			hits = append(hits, poolSearchHit{p.Name, title, value, coin + " " + p.Coin + " " + terms, base + "#" + anchor})
		}
		add("矿池设置", coin+" · "+p.Connection.Bind, "编辑 配置 名称 币种", "Name")
		hits = append(hits, poolSearchHit{p.Name, "矿机列表", coin + " · 矿工连接和份额", "矿工列表 workers 算力", poolPageURL("worker", p.Name)})
		add("监听地址", p.Connection.Bind, "连接 端口 bind port", "bind")
		add("监听协议", transportLabel(p.Connection.Tls.Enable), "连接 TCP SSL TLS", "listenTLS")
		if p.Connection.Tls.Enable {
			add("监听证书", "矿机连接使用的证书", "TLS SSL", "certificateId")
		}
		add("抽水设置", fmt.Sprintf("%g%%", p.FeeConfig.Pct), "费用 比例 fee", "feePct")
		cycle := p.CycleSeconds
		if cycle == 0 {
			cycle = 3600
		}
		add("抽水周期", fmt.Sprintf("%d 秒", cycle), "费用 cycle", "cycle")
		add("抽水钱包", "费用账户", "地址 wallet", "feeWallet")
		add("抽水密码策略", "矿工密码与难度", "费用 password", "feePasswordMode")
		addUp := func(label, id, selector string, u config.Upstream, on, main bool) {
			if u.Address == "" || u.Address == ":" {
				return
			}
			anchor, detail := id+"Address", u.Address+" · "+transportLabel(u.Tls)
			if !on {
				anchor, detail = selector, detail+" · 未启用"
			}
			add(label, detail, "地址 上游 upstream", anchor)
			if on {
				custom := !main || !u.InheritAgent
				if main {
					inherit := "自定义"
					if u.InheritAgent {
						inherit = "继承矿机"
						custom = false // The UA field is hidden while the address inherits.
					}
					add(label+" 矿机 UA", inherit, "代理标识 userAgent agent 继承", id+"InheritUA")
				}
				if custom {
					add(label+" UA", p.AgentFor(u), "代理标识 userAgent", id+"UA")
				}
				if u.Tls {
					profile := u.TlsProfile
					if profile == "" {
						profile = "默认"
					}
					add(label+" TLS 握手指纹", profile, "SSL 指纹 profile", id+"Profile")
				}
				if u.Proxy != "" && u.Proxy != ":" {
					add(label+" SOCKS5", u.Proxy, "代理地址", id+"Proxy")
				}
			}
		}
		routes := p.EnabledAutoRoutes()
		primary := coin
		if p.Coin == "auto" {
			primary = "XMR"
			addUp("PRL 主上游", "prl", "prlEnabled", p.PRLUpstream, routes.PRL, true)
			addUp("PRL 抽水上游", "feePrl", "prlEnabled", p.FeeConfig.PRLUpstream, routes.PRL, false)
			addUp("XTM-RX 主上游", "xtm", "xtmEnabled", p.XTMRXUpstream, routes.XTMRX, true)
			addUp("XTM-RX 抽水上游", "feeXtm", "xtmEnabled", p.FeeConfig.XTMRXUpstream, routes.XTMRX, false)
		}
		addUp(primary+" 主上游", "up", "xmrEnabled", p.Upstream, p.Coin != "auto" || routes.XMR, true)
		addUp(primary+" 抽水上游", "fee", "xmrEnabled", p.FeeConfig.Upstream, p.Coin != "auto" || routes.XMR, false)
	}
	_, _ = ctx.JSON(hits)
}
