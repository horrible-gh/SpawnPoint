package requesttransport

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestRegisteredRemoteProxyRequiresActualPeerAndCompleteHeaders(t *testing.T) {
	peers := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("2001:db8::/64")}
	for _, tc := range []struct {
		name string
		mode string
		edit func(*http.Request)
		want bool
	}{
		{name: "registered IPv4", want: true},
		{name: "registered mapped IPv4", edit: func(r *http.Request) { r.RemoteAddr = "[::ffff:192.0.2.10]:32100" }, want: true},
		{name: "registered IPv6", edit: func(r *http.Request) { r.RemoteAddr = "[2001:db8::10]:32100" }, want: true},
		{name: "loopback optout independent", mode: "0", want: true},
		{name: "loopback unknown mode independent", mode: "invalid", want: true},
		{name: "outside CIDR", edit: func(r *http.Request) { r.RemoteAddr = "192.0.3.10:32100" }},
		{name: "forwarded for cannot authorize peer", edit: func(r *http.Request) {
			r.RemoteAddr = "192.0.3.10:32100"
			r.Header.Set("X-Forwarded-For", "192.0.2.10")
		}},
		{name: "hostname cannot authorize peer", edit: func(r *http.Request) { r.RemoteAddr = "storage.local:32100" }},
		{name: "malformed peer brackets", edit: func(r *http.Request) { r.RemoteAddr = "[[192.0.2.10]]" }},
		{name: "malformed peer port", edit: func(r *http.Request) { r.RemoteAddr = "192.0.2.10:not-a-port" }},
		{name: "missing peer port", edit: func(r *http.Request) { r.RemoteAddr = "192.0.2.10" }},
		{name: "HTTP frontend", edit: func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }},
		{name: "duplicate scheme", edit: func(r *http.Request) { r.Header.Add("X-Forwarded-Proto", "https") }},
		{name: "scheme list", edit: func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https,http") }},
		{name: "missing scheme", edit: func(r *http.Request) { r.Header.Del("X-Forwarded-Proto") }},
		{name: "wrong host", edit: func(r *http.Request) { r.Header.Set("X-Forwarded-Host", "attacker.invalid") }},
		{name: "duplicate host", edit: func(r *http.Request) { r.Header.Add("X-Forwarded-Host", r.Host) }},
		{name: "missing host despite legacy mode", mode: "1", edit: func(r *http.Request) { r.Header.Del("X-Forwarded-Host") }},
		{name: "missing client despite legacy mode", mode: "1", edit: func(r *http.Request) { r.Header.Del("X-Forwarded-For") }},
		{name: "invalid forwarded client", edit: func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.10, invalid") }},
		{name: "duplicate forwarded client", edit: func(r *http.Request) { r.Header.Add("X-Forwarded-For", "192.0.2.10") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(proxySetting, tc.mode)
			r := proxyRequest()
			r.RemoteAddr = "192.0.2.10:32100"
			if tc.edit != nil {
				tc.edit(r)
			}
			r = WithTrustedProxies(r, peers)
			if got := HTTPS(r); got != tc.want {
				t.Fatalf("HTTPS=%v, want %v", got, tc.want)
			}
			if DirectLocal(r) {
				t.Fatal("registered proxy became a direct local request")
			}
		})
	}
}

func TestTrustedProxyRequestSnapshotAndLoopbackPolicy(t *testing.T) {
	t.Setenv(proxySetting, "0")
	peers := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	r := proxyRequest()
	r.RemoteAddr = "192.0.2.10:32100"
	r = WithTrustedProxies(r, peers)
	peers[0] = netip.MustParsePrefix("198.51.100.0/24")
	if !HTTPS(r) {
		t.Fatal("in-flight request lost its immutable trust snapshot")
	}
	if HTTPS(WithTrustedProxies(r, peers)) || HTTPS(WithTrustedProxies(r, nil)) {
		t.Fatal("later policy evaluation retained a stale context marker")
	}
	if !SameOrigin(r) {
		t.Fatal("registered HTTPS proxy origin was rejected")
	}
	r.Header.Set("Origin", "http://spawnpoint.prd")
	if SameOrigin(r) {
		t.Fatal("registered proxy disabled Origin scheme validation")
	}
	loopbackRequest := proxyRequest()
	if HTTPS(WithTrustedProxies(loopbackRequest, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")})) {
		t.Fatal("registered range overrode explicit loopback optout")
	}
}
