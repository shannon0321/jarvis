package modelhttp

import (
	"cmp"
	"net/http"
	"net/url"

	"golang.org/x/net/http/httpproxy"
)

const OpenCodeSessionEnv = "PERSONA_OPENCODE_SESSION"

// GatewayClient sends the request through the proxy env names for it (lower case first, as the runtime under Claude
// Code reads them) and follows no redirect, as Claude Code's own request does not.
func GatewayClient(env map[string]string) *http.Client {
	dt, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{Transport: http.DefaultTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	cfg := httpproxy.Config{
		HTTPProxy:  cmp.Or(env["http_proxy"], env["HTTP_PROXY"]),
		HTTPSProxy: cmp.Or(env["https_proxy"], env["HTTPS_PROXY"]),
		NoProxy:    cmp.Or(env["no_proxy"], env["NO_PROXY"]),
	}
	proxy := cfg.ProxyFunc()
	t := dt.Clone()
	t.Proxy = func(r *http.Request) (*url.URL, error) { return proxy(r.URL) }
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
