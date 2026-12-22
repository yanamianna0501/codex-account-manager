package server_test

import (
	"testing"

	. "github.com/yanamianna0501/codex-account-manager/internal/testkit"
)

func TestDisableBatch(t *testing.T) {
	c := setup(t)
	const path = "degradation/disable-batch"
	for _, origin := range []string{"", "https://invalid.test", "http://" + host} {
		r := request("POST", "/api/"+path, "{}")
		r.Header.Set("Origin", origin)
		if origin == "http://"+host {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		c.send(r, 403)
	}
	c.post("slots/acc2/disable", nil)
	version := c.get("routing/state")["routingVersion"]
	large := make([]string, 101)
	for i := range large {
		large[i] = "acc1"
	}
	for _, slots := range []any{nil, []string{}, large, []string{"acc1", "missing"}, []string{"acc1", "../bad"}, []any{12}} {
		c.call("POST", path, M{"slots": slots, "expectedRoutingVersion": version}, 400)
	}
	c.call("POST", path, M{"slots": []string{"acc1"}}, 400)
	c.call("POST", path, M{"slots": []string{"acc1"}, "disabled": false, "expectedRoutingVersion": version}, 400)
	body := M{"slots": []string{"acc1", "acc2", "acc3"}, "expectedRoutingVersion": version}
	result := c.post(path, body)
	Equal(t, result["disabled"], []any{"acc1", "acc3"})
	Equal(t, result["skipped"], []any{"acc2"})
	Equal(t, result["changed"], true)
	after := c.get("routing/state")
	Equal(t, after["disabled"], []any{"acc1", "acc2", "acc3"})
	Equal(t, result["routingVersion"], after["routingVersion"])
	c.call("POST", path, body, 409)
}
