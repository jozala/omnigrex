package ui

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// ownHostOnly refuses a request whose host is neither localhost, nor an IP
// address, nor the host of the address of the UI, "" for none. The single-user
// mode needs this: it takes everybody for its person, so a site whose name comes
// to resolve to Omnigrex could otherwise read and write in their name from its
// own origin (DNS rebinding). Nobody can give an IP address or localhost another
// meaning in a browser. Behind a proxy the host is the proxy's matter.
func ownHostOnly(address string, next http.Handler) http.Handler {
	own := ""
	if parsed, err := url.Parse(address); err == nil {
		own = parsed.Hostname()
	}
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		// The port is whatever the listener is published at.
		host := ""
		if parsed, err := url.Parse("http://" + request.Host); err == nil && parsed.Host == request.Host {
			host = parsed.Hostname()
		}
		_, notAddress := netip.ParseAddr(host)
		if host == "" || notAddress != nil && !strings.EqualFold(host, "localhost") && !strings.EqualFold(host, own) {
			deny(response, request, http.StatusForbidden, "Omnigrex is not served at this host. Open it at localhost, at an IP address, or at the address in OMNIGREX_UI_URL.")
			return
		}
		next.ServeHTTP(response, request)
	})
}
