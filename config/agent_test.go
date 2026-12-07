package config

import "testing"

func TestFeeAddressNeverCarriesInheritance(t *testing.T) {
	pool := Pool{Name: "p", Coin: "xmr", Upstream: Upstream{Address: "user:1", InheritAgent: true},
		FeeConfig: FeeState{Upstream: Upstream{Address: "fee:1", InheritAgent: true}}}
	pool.Connection.Bind = "127.0.0.1:7000"
	if r := pool.ResolveRoute("xmr"); r.Fee.InheritAgent || !r.User.InheritAgent {
		t.Fatal("a separate fee address must announce its own agent")
	}
	if err := pool.Validate(); err != nil || pool.FeeConfig.Upstream.InheritAgent || !pool.Upstream.InheritAgent {
		t.Fatal("validation must drop the flag from fee addresses only:", err)
	}
	// Without a separate address the fee login shares the user route's policy.
	shared := Pool{Coin: "xmr", Upstream: Upstream{Address: "user:1", InheritAgent: true}}
	if r := shared.ResolveRoute("xmr"); !r.Fee.InheritAgent {
		t.Fatal("an address shared with the user route keeps that route's policy")
	}
}
