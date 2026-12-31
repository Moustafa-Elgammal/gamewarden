package docs

import (
	"os"
	"strings"
	"testing"
)

// With --client-ip-header the gateway trusts the first value of X-Forwarded-For. The proxy in front
// must therefore replace what a client sends. $proxy_add_x_forwarded_for appends to it.
func TestDevProxyReplacesTheClientAddress(t *testing.T) {
	b, err := os.ReadFile("../../deploy/nginx/gateway.conf")
	if err != nil {
		t.Fatal(err)
	}
	conf := string(b)
	if strings.Contains(conf, "$proxy_add_x_forwarded_for") {
		t.Error("the proxy appends to a client's X-Forwarded-For; set it to $remote_addr")
	}
	if locations, set := strings.Count(conf, "proxy_pass "), strings.Count(conf, "X-Forwarded-For $remote_addr;"); locations == 0 || set != locations {
		t.Errorf("%d of %d locations set X-Forwarded-For to $remote_addr", set, locations)
	}
}
