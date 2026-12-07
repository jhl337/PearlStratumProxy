package config

import (
	"strings"
	"testing"
)

func TestAutoFeeEndpointValidation(t *testing.T) {
	pool := Pool{Name: "test", Coin: "auto", Upstream: Upstream{Address: "xmr.example:1"}, PRLUpstream: Upstream{Address: "prl.example:2"}, XTMRXUpstream: Upstream{Address: "xtm.example:3"}}
	pool.Connection.Bind = "127.0.0.1:0"
	if err := pool.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*Upstream{&pool.FeeConfig.Upstream, &pool.FeeConfig.PRLUpstream, &pool.FeeConfig.XTMRXUpstream} {
		*u = Upstream{Address: "fee.example:5", Fingerprint: strings.Repeat("ab", 32)}
		if err := pool.Validate(); err == nil {
			t.Fatal("accepted a certificate pin on plaintext")
		}
		u.Tls = true
		if err := pool.Validate(); err != nil {
			t.Fatal(err)
		}
		u.UserAgent = "invalid\r\nagent"
		if err := pool.Validate(); err == nil {
			t.Fatal("accepted a newline in the fee upstream UA")
		}
		*u = Upstream{}
	}
}
