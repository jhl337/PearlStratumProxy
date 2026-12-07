package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAutoRouteCombinations(t *testing.T) {
	p := Pool{Name: "routes", Coin: "auto", Upstream: Upstream{Address: "xmr.example:1"}, PRLUpstream: Upstream{Address: "prl.example:2"}, XTMRXUpstream: Upstream{Address: "xtm.example:3"}}
	p.Connection.Bind = "127.0.0.1:0"
	p.FeeConfig.Upstream = Upstream{Address: "fee.example:4", Tls: true}
	for mask := 0; mask < 8; mask++ {
		p.AutoRoutes = &AutoRoutes{XMR: mask&1 != 0, PRL: mask&2 != 0, XTMRX: mask&4 != 0}
		err := p.Validate()
		if mask == 0 {
			if err == nil || err.Error() != "自动模式必须至少启用一个主上游" {
				t.Fatalf("all-off save: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("mask %d: %v", mask, err)
		}
		b, err := yaml.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var loaded Pool
		if err := yaml.Unmarshal(b, &loaded); err != nil {
			t.Fatal(err)
		}
		if loaded.AutoRoutes == nil || *loaded.AutoRoutes != *p.AutoRoutes || loaded.Upstream != p.Upstream || loaded.FeeConfig.Upstream != p.FeeConfig.Upstream {
			t.Fatalf("mask %d lost selection or saved settings", mask)
		}
		for i, coin := range []string{"xmr", "prl", "xtmrx"} {
			r := loaded.ResolveRoute(coin)
			on := mask&(1<<i) != 0
			if (r.User.Address != "") != on || (r.Fee.Address != "") != on {
				t.Fatalf("mask %d selected wrong route for %s: %+v", mask, coin, r)
			}
		}
	}
	p.AutoRoutes = nil
	p.XTMRXUpstream = Upstream{}
	if err := p.Validate(); err != nil || p.EnabledAutoRoutes() != (AutoRoutes{XMR: true, PRL: true}) {
		t.Fatalf("legacy route selection changed: %v", err)
	}
}

func TestDisabledAutoRouteDraft(t *testing.T) {
	p := Pool{Name: "draft", Coin: "auto", AutoRoutes: &AutoRoutes{PRL: true}, PRLUpstream: Upstream{Address: "prl.example:1"}}
	p.Connection.Bind = "127.0.0.1:0"
	p.FeeConfig.Upstream.Address = "incomplete"
	p.WarmProfiles = []WarmProfile{{Coin: "xmr", Params: map[string]interface{}{"login": "worker"}}}
	if err := p.Validate(); err != nil || p.FeeConfig.Upstream.Address != "incomplete" || p.ResolveRoute("moneroocean").User.Address != "" {
		t.Fatalf("inactive XMR settings should be retained but not used: %v", err)
	}
	p.AutoRoutes.XMR = true
	p.WarmProfiles = nil
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "XMR 主上游") {
		t.Fatalf("enabled XMR must have a valid address: %v", err)
	}
	p.Upstream.Address = "xmr.example:1"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "抽水上游") {
		t.Fatalf("re-enabled XMR fee override must also be validated: %v", err)
	}
}
