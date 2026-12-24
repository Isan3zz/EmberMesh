package mesh

import (
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"tailscale.com/net/tshttpproxy"
)

var (
	enterpriseMeshProxy atomic.Pointer[url.URL]
	initProxyOnce       sync.Once
	initProxyErr        error
)

// InitMeshProxyIsolation isolates tsnet control/DERP proxy lookups from OS-level
// system proxies (e.g. Clash/Surge on Windows/macOS). Must be called before tsnet.Server.Start.
func InitMeshProxyIsolation(initialProxy string) error {
	if err := UpdateEnterpriseMeshProxy(initialProxy); err != nil {
		return err
	}
	initProxyOnce.Do(func() {
		initProxyErr = tshttpproxy.SetProxyFunc(func(_ *url.URL) (*url.URL, error) {
			return enterpriseMeshProxy.Load(), nil
		})
	})
	return initProxyErr
}

// UpdateEnterpriseMeshProxy updates the optional corporate HTTP proxy for tsnet.
// Passing an empty string forces direct domestic connectivity.
func UpdateEnterpriseMeshProxy(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		enterpriseMeshProxy.Store(nil)
		tshttpproxy.InvalidateCache()
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return err
	}
	enterpriseMeshProxy.Store(u)
	tshttpproxy.InvalidateCache()
	return nil
}
