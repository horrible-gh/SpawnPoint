package access

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func remoteProxyRequest(method, path, peer string, cookie *http.Cookie, csrf string, body any) *http.Request {
	r := sessionRequest(method, path, cookie, csrf, body)
	r.TLS = nil
	r.Host = "spawnpoint.pi"
	r.RemoteAddr = peer
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", r.Host)
	r.Header.Set("X-Forwarded-For", "198.51.100.25")
	r.Header.Set("Origin", "https://spawnpoint.pi")
	return r
}

func remoteProxyCall(m *Manager, method, path, peer string, cookie *http.Cookie, csrf string, body any) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	m.ServeHTTP(w, remoteProxyRequest(method, path, peer, cookie, csrf, body))
	return w
}

func TestTrustedProxySettingsApplyImmediatelyAndPersist(t *testing.T) {
	t.Setenv("SPAWNPOINT_TRUST_LOOPBACK_PROXY", "")
	m, path, _ := sessionFixture(t)
	m.runner = &processOrderRunner{}
	p, cookie := sessionIssue(t, m, false, nil)
	peer := "192.0.2.10:41000"
	if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatal("unregistered peer authenticated using forwarded headers")
	}
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &TrustedProxy{Name: " Storage Caddy ", Address: "192.0.2.99/24", Enabled: true}}
	w := sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in)
	if w.Code != 200 {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	proxy := m.state.TrustedProxies[0]
	if proxy.Name != "Storage Caddy" || proxy.Address != "192.0.2.0/24" || proxy.ID == "" {
		t.Fatalf("address/name not canonical: %+v", proxy)
	}
	for _, peer := range []string{"192.0.2.10:41000", "[::ffff:192.0.2.10]:41000"} {
		if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) == nil {
			t.Fatalf("new trusted peer requires restart: %s", peer)
		}
	}
	if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", "192.0.3.10:41000", cookie, "", nil)) != nil {
		t.Fatal("trust escaped its registered CIDR")
	}
	loaded, err := New(m.db, m.runner, m.next, nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.state.TrustedProxies) != 1 || sessionUser(t, remoteProxyCall(loaded, "GET", "/auth/me", peer, cookie, "", nil)) == nil {
		t.Fatal("restart lost trusted proxy policy or peer matching")
	}
	snapshot, err := m.snapshot(p)
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot["db"].(map[string]any)
	if len(db["trustedProxies"].([]TrustedProxy)) != 1 || db["proxyPolicy"].(map[string]string)["loopbackMode"] != "auto" {
		t.Fatal("administrator snapshot is missing proxy policy")
	}
	for _, user := range []string{"viewer", "reference", "developer"} {
		principal, err := m.issueSession(httptest.NewRecorder(), sessionRequest("GET", "/auth/me", nil, "", nil), *m.state.user(user), false)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := m.snapshot(principal)
		if err != nil {
			t.Fatal(err)
		}
		db := snapshot["db"].(map[string]any)
		if len(db["trustedProxies"].([]TrustedProxy)) != 0 || db["proxyPolicy"] != nil {
			t.Fatal("proxy administration leaked to non-admin snapshot")
		}
	}
	publicInfo := remoteProxyCall(m, "GET", "/auth/me", peer, nil, "", nil)
	if strings.Contains(publicInfo.Body.String(), proxy.Address) {
		t.Fatal("unauthenticated identity endpoint exposes the allowlist")
	}

	// Revocation can be submitted over the proxy being revoked. That request
	// uses its immutable snapshot; the following request loses transport trust.
	proxy.Enabled = false
	in = AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &proxy}
	w = remoteProxyCall(m, "POST", "/api/access/admin", peer, cookie, p.CSRF, in)
	if w.Code != 200 || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatalf("disable did not revoke next session request: %d %s", w.Code, w.Body.String())
	}
	proxy.Enabled = true
	in = AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &proxy}
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 {
		t.Fatalf("enable: %s", w.Body.String())
	}
	in = AdminInput{Action: "proxy.delete", Revision: m.revision, ID: proxy.ID}
	w = remoteProxyCall(m, "POST", "/api/access/admin", peer, cookie, p.CSRF, in)
	if w.Code != 200 || len(m.state.TrustedProxies) != 0 || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatalf("delete did not revoke next session request: %d %s", w.Code, w.Body.String())
	}
	var count int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM access_audit WHERE action LIKE '신뢰 프록시 %'").Scan(&count); err != nil || count != 4 {
		t.Fatalf("proxy changes missing audit entries: count=%d err=%v", count, err)
	}
}

func TestTrustedRemoteProxyLoginCookiesAndBearerRevocation(t *testing.T) {
	m, _ := bootstrapFixture(t)
	password := "long-trusted-proxy-test-password"
	w := bootstrapCall(m, "/auth/setup", loginInput{Login: "admin", Password: password, SetupToken: m.setupToken})
	if w.Code != 200 {
		t.Fatalf("setup: %s", w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	var identity struct {
		CSRF string `json:"csrf"`
		User User   `json:"user"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &identity); err != nil {
		t.Fatal(err)
	}
	peer := "192.0.2.10:41000"
	credentials := loginInput{Method: "local", Login: "admin", Password: password}
	if w = remoteProxyCall(m, "POST", "/auth/login", peer, nil, "", credentials); w.Code != 403 {
		t.Fatal("unregistered proxy can submit login credentials")
	}
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &TrustedProxy{Name: "Caddy", Address: "192.0.2.10", Enabled: true}}
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, identity.CSRF, in); w.Code != 200 {
		t.Fatalf("register: %s", w.Body.String())
	}
	proxyID := m.state.TrustedProxies[0].ID
	w = remoteProxyCall(m, "POST", "/auth/login", peer, nil, "", credentials)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("trusted login: %d %s", w.Code, w.Body.String())
	}
	secureCookie := w.Result().Cookies()[0]
	if !secureCookie.Secure || !secureCookie.HttpOnly || secureCookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("remote trusted-proxy login weakened cookie attributes")
	}
	if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, secureCookie, "", nil)) == nil {
		t.Fatal("new HTTPS cookie does not authenticate behind registered proxy")
	}
	tokenInput := AdminInput{Action: "token.create", Revision: m.revision, Name: "test", Owner: identity.User.ID, Scope: "pg-default", Level: 1, Expiry: m.now().Add(24 * time.Hour).Format("2006-01-02")}
	w = sessionCall(m, "POST", "/api/access/admin", cookie, identity.CSRF, tokenInput)
	if w.Code != 200 {
		t.Fatalf("token: %s", w.Body.String())
	}
	var result struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Secret == "" {
		t.Fatal("missing test token")
	}
	callBearer := func(method, path string, body any) *httptest.ResponseRecorder {
		r := remoteProxyRequest(method, path, peer, nil, "", body)
		r.Header.Set("Authorization", "Bearer "+result.Secret)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w
	}
	if sessionUser(t, callBearer("GET", "/auth/me", nil)) == nil {
		t.Fatal("valid bearer not accepted over trusted HTTPS proxy")
	}
	deleteInput := AdminInput{Action: "proxy.delete", Revision: m.revision, ID: proxyID}
	if w = callBearer("POST", "/api/access/admin", deleteInput); w.Code != 403 {
		t.Fatal("API token with admin owner can change proxy trust")
	}
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, identity.CSRF, deleteInput); w.Code != 200 {
		t.Fatalf("delete: %s", w.Body.String())
	}
	if sessionUser(t, callBearer("GET", "/auth/me", nil)) != nil || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, secureCookie, "", nil)) != nil {
		t.Fatal("revocation retained bearer/session transport trust")
	}
}

func TestTrustedProxyMutationAuthorizationAndValidation(t *testing.T) {
	m, _, now := sessionFixture(t)
	p, cookie := sessionIssue(t, m, false, nil)
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &TrustedProxy{Name: "Caddy", Address: "192.0.2.10", Enabled: true}}
	before := m.revision
	if w := sessionCall(m, "POST", "/api/access/admin", cookie, "", in); w.Code != 403 {
		t.Fatal("proxy change omitted CSRF validation")
	}
	w := httptest.NewRecorder()
	_, err := m.issueSession(w, sessionRequest("GET", "/auth/me", nil, "", nil), *m.state.user("developer"), false)
	if err != nil {
		t.Fatal(err)
	}
	devCookie := w.Result().Cookies()[0]
	var csrf string
	if err := m.db.QueryRow("SELECT csrf FROM access_session WHERE token_digest=?", digest(devCookie.Value)).Scan(&csrf); err != nil {
		t.Fatal(err)
	}
	if w = sessionCall(m, "POST", "/api/access/admin", devCookie, csrf, in); w.Code != 403 {
		t.Fatal("non-admin changed proxy trust")
	}
	in.Revision--
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 409 {
		t.Fatal("stale policy revision overwrote proxy trust")
	}
	in.Revision = before
	for _, address := range []string{"storage.local", "http://192.0.2.10", "192.0.2.10:7527", "0.0.0.0/0", "::/0", "0.0.0.0", "::", "127.0.0.1", "126.0.0.1/7", "::1", "::ffff:127.0.0.1/128", "224.0.0.1", "ff02::1", "255.255.255.255", "192.0.2.1/33", "2001:db8::1/129", "fe80::1%eth0"} {
		in.Proxy.Address = address
		if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 400 {
			t.Fatalf("invalid proxy address %q accepted: %d %s", address, w.Code, w.Body.String())
		}
	}
	if m.revision != before || len(m.proxyPeers) != 0 || len(m.state.TrustedProxies) != 0 {
		t.Fatal("rejected changes modified policy")
	}
	in.Proxy.Address = "::ffff:192.0.2.10/128"
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 || m.state.TrustedProxies[0].Address != "192.0.2.10" {
		t.Fatalf("mapped single IP not normalized: %d %s", w.Code, w.Body.String())
	}
	in.Revision = m.revision
	in.Proxy.Address = "192.0.2.10/32"
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 400 {
		t.Fatal("equivalent duplicate IP accepted")
	}
	in.Proxy.Address = "2001:db8::ABCD/64"
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 || m.state.TrustedProxies[1].Address != "2001:db8::/64" {
		t.Fatalf("IPv6 prefix not normalized: %d %s", w.Code, w.Body.String())
	}
	// Trust is a transport-security boundary even when ordinary policy edits
	// have their optional reauthentication setting disabled.
	next, _ := cloneState(m.state)
	next.Settings.Reauth = false
	if err := m.commit(next, "test", "fixture", "", ""); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(601 * time.Second)
	in.Revision = m.revision
	in.Proxy.Address = "198.51.100.10"
	if w = sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 403 || !strings.Contains(w.Body.String(), "reauth_required") {
		t.Fatalf("proxy trust bypassed recent-auth requirement: %d %s", w.Code, w.Body.String())
	}
}

func TestTrustedProxyFailedCommitDoesNotChangeLiveTrust(t *testing.T) {
	for _, failure := range []string{"policy", "audit"} {
		t.Run(failure, func(t *testing.T) {
			m, _, _ := sessionFixture(t)
			p, cookie := sessionIssue(t, m, false, nil)
			trigger := "CREATE TRIGGER reject_proxy BEFORE UPDATE ON access_state BEGIN SELECT RAISE(FAIL, 'test policy failure'); END"
			if failure == "audit" {
				trigger = "CREATE TRIGGER reject_proxy_audit BEFORE INSERT ON access_audit BEGIN SELECT RAISE(FAIL, 'test audit failure'); END"
			}
			if _, err := m.db.Exec(trigger); err != nil {
				t.Fatal(err)
			}
			before := m.revision
			in := AdminInput{Action: "proxy.upsert", Revision: before, Proxy: &TrustedProxy{Name: "Caddy", Address: "192.0.2.10", Enabled: true}}
			w := sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in)
			if w.Code != 503 || m.revision != before || len(m.state.TrustedProxies) != 0 || len(m.proxyPeers) != 0 {
				t.Fatalf("failed transaction changed live trust: %d %s", w.Code, w.Body.String())
			}
			var raw string
			if err := m.db.QueryRow("SELECT document FROM access_state WHERE id=1").Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var saved State
			if err := json.Unmarshal([]byte(raw), &saved); err != nil || len(saved.TrustedProxies) != 0 {
				t.Fatalf("failed transaction persisted proxy: %v", err)
			}
			if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", "192.0.2.10:41000", cookie, "", nil)) != nil {
				t.Fatal("failed save nevertheless allowed proxy authentication")
			}
		})
	}
}

func TestTrustedProxyLegacyPolicyAndManagerIsolation(t *testing.T) {
	m, path, _ := sessionFixture(t)
	p, cookie := sessionIssue(t, m, false, nil)
	other, _, _ := sessionFixture(t)
	_, otherCookie := sessionIssue(t, other, false, nil)
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &TrustedProxy{Name: "Caddy", Address: "192.0.2.10", Enabled: true}}
	if w := sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if sessionUser(t, remoteProxyCall(other, "GET", "/auth/me", "192.0.2.10:41000", otherCookie, "", nil)) != nil {
		t.Fatal("proxy configuration leaked into another manager")
	}
	// Existing databases have no trustedProxies field; loading them must add
	// no remote trust and must not require a destructive policy reset.
	var raw string
	if err := m.db.QueryRow("SELECT document FROM access_state WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		t.Fatal(err)
	}
	delete(document, "trustedProxies")
	b, _ := json.Marshal(document)
	if _, err := m.db.Exec("UPDATE access_state SET document=? WHERE id=1", string(b)); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.db, nil, http.NotFoundHandler(), nil, path)
	if err != nil || len(loaded.proxyPeers) != 0 {
		t.Fatalf("legacy state failed safe migration: %v", err)
	}
	document["trustedProxies"] = []TrustedProxy{{ID: "proxy-invalid", Name: "Invalid", Address: "0.0.0.0/0", Enabled: true}}
	b, _ = json.Marshal(document)
	if _, err := m.db.Exec("UPDATE access_state SET document=? WHERE id=1", string(b)); err != nil {
		t.Fatal(err)
	}
	if loaded, err := New(m.db, nil, http.NotFoundHandler(), nil, path); err == nil || loaded != nil {
		t.Fatal("corrupt proxy policy started with implicit broad trust")
	}
}
