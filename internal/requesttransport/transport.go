// Package requesttransport provides the single transport trust boundary used by
// login, session cookies, origin checks and OS execution credentials.
package requesttransport

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

const proxySetting = "SPAWNPOINT_TRUST_LOOPBACK_PROXY"

type trustedProxyKey struct{}

// WithTrustedProxies snapshots whether this request's actual socket peer is
// covered by the administrator's current policy. Forwarded client addresses
// never participate in this decision. The context marker is not HTTP input.
func WithTrustedProxies(r *http.Request, peers []netip.Prefix) *http.Request {
	peerAddress, err := netip.ParseAddrPort(r.RemoteAddr)
	trusted := false
	if err == nil {
		ip := peerAddress.Addr().Unmap().WithZone("")
		for _, peer := range peers {
			if peer.Contains(ip) {
				trusted = true
				break
			}
		}
	}
	return r.WithContext(context.WithValue(r.Context(), trustedProxyKey{}, trusted))
}

// LoopbackMode describes the built-in policy without exposing environment
// configuration to the UI. Explicit remote proxy settings are independent.
func LoopbackMode() string {
	switch strings.TrimSpace(os.Getenv(proxySetting)) {
	case "", "auto":
		return "auto"
	case "1":
		return "legacy"
	default:
		return "disabled"
	}
}

func loopback(s string) bool {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = strings.Trim(s, "[]")
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func localHost(s string) bool {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	return strings.EqualFold(host, "localhost") || loopback(s)
}

// DirectLocal excludes forwarded requests, even when a proxy rewrites Host to
// localhost. A local proxy's HTTP frontend must never get the CLI exception.
func DirectLocal(r *http.Request) bool {
	if !loopback(r.RemoteAddr) || !localHost(r.Host) {
		return false
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if len(r.Header.Values(name)) != 0 {
			return false
		}
	}
	return true
}

// scalar rejects duplicate/comma-joined proxy metadata instead of guessing
// which hop is authoritative. It never changes the request's Host or peer.
func scalar(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 {
		return "", false
	}
	value := strings.TrimSpace(values[0])
	return value, value != "" && !strings.ContainsAny(value, ",\r\n")
}

func validForwardedFor(r *http.Request) bool {
	values := r.Header.Values("X-Forwarded-For")
	if len(values) != 1 || len(values[0]) > 2048 {
		return false
	}
	ips := strings.Split(values[0], ",")
	if len(ips) > 32 {
		return false
	}
	for _, value := range ips {
		if net.ParseIP(strings.TrimSpace(value)) == nil {
			return false
		}
	}
	return true
}

// HTTPS recognizes direct TLS, a same-machine reverse proxy, or an explicitly
// registered remote proxy. With no loopback setting,
// the complete Caddy-style tuple is required: one https scheme, the original
// Host unchanged, and valid client-IP metadata. The actual socket peer MUST be
// loopback or match the administrator's policy; unregistered peers cannot turn
// HTTP into HTTPS with forged headers. Registered remote peers always require
// the complete tuple, regardless of the legacy loopback setting.
//
// This deliberately trusts local OS processes, not untrusted local tenants.
// The reverse proxy must overwrite these headers (Caddy does by default).
// "0" disables proxy trust; "1" preserves the explicit legacy opt-in for a
// proxy that only supplies the scheme. Unknown settings fail closed.
func HTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	legacy := false
	if loopback(r.RemoteAddr) {
		mode := LoopbackMode()
		if mode == "disabled" {
			return false
		}
		legacy = mode == "legacy"
	} else if trusted, _ := r.Context().Value(trustedProxyKey{}).(bool); !trusted {
		return false
	}
	proto, ok := scalar(r, "X-Forwarded-Proto")
	if !ok || proto != "https" {
		return false
	}
	if !legacy || len(r.Header.Values("X-Forwarded-Host")) != 0 {
		host, valid := scalar(r, "X-Forwarded-Host")
		if !valid || !strings.EqualFold(host, r.Host) {
			return false
		}
	}
	if !legacy || len(r.Header.Values("X-Forwarded-For")) != 0 {
		if !validForwardedFor(r) {
			return false
		}
	}
	return true
}

func Secure(r *http.Request) bool { return DirectLocal(r) || HTTPS(r) }

func SameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	u, err := url.Parse(origins[0])
	scheme := "http"
	if HTTPS(r) {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && strings.EqualFold(u.Host, r.Host) &&
		u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}
