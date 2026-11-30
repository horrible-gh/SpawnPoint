package access

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func proxyCLIRequest(method, path string, body any) *http.Request {
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:7527"+path, bytes.NewReader(data))
	r.RemoteAddr = "127.0.0.1:41000"
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func proxyCLICall(m *Manager, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	return w
}

func proxyCLIHandshake(t *testing.T, m *Manager) ProxyCLIInfo {
	t.Helper()
	nonce := strings.Repeat("a1", 32)
	w := proxyCLICall(m, proxyCLIRequest("GET", "/auth/proxy-cli-info?nonce="+nonce, nil))
	if w.Code != 200 {
		t.Fatalf("CLI handshake: %d %s", w.Code, w.Body.String())
	}
	var info ProxyCLIInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.Nonce != nonce || !validSetupNonce(info.Challenge) || !sameSecret(info.Proof, ProxyCLIServerProof(m.proxyCLIKey, info)) {
		t.Fatal("CLI server identity not bound to its challenge and metadata")
	}
	if strings.Contains(w.Body.String(), m.proxyCLIKey) || strings.Contains(w.Body.String(), m.setupToken) && m.setupToken != "" {
		t.Fatal("CLI handshake disclosed a local credential")
	}
	return info
}

func proxyCLISign(m *Manager, info ProxyCLIInfo, command ProxyCLICommand) ProxyCLICommand {
	command.Nonce, command.Challenge, command.Revision = info.Nonce, info.Challenge, info.Revision
	command.Proof = ProxyCLICommandProof(m.proxyCLIKey, command)
	return command
}

func proxyCLIRun(t *testing.T, m *Manager, command ProxyCLICommand, wantStatus int) (ProxyCLIResult, *httptest.ResponseRecorder) {
	t.Helper()
	command = proxyCLISign(m, proxyCLIHandshake(t, m), command)
	w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command))
	if w.Code != wantStatus {
		t.Fatalf("CLI %s: %d, want %d: %s", command.Action, w.Code, wantStatus, w.Body.String())
	}
	var result ProxyCLIResult
	if wantStatus == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.Revision != m.revision || result.Proxies == nil {
			t.Fatal("CLI result missing committed state")
		}
	}
	return result, w
}

func proxyCLIString(value string) *string { return &value }
func proxyCLIBool(value bool) *bool       { return &value }

func TestProxyCLIWorksBeforeBootstrapAndKeySurvivesEnrollmentAndRestart(t *testing.T) {
	m, path := bootstrapFixture(t)
	key := m.proxyCLIKey
	if key == "" || key == m.setupToken {
		t.Fatal("CLI key must be present and independent of bootstrap")
	}
	info := proxyCLIHandshake(t, m)
	if info.DBPath != path || info.KeyPath != path+".local-admin-key" {
		t.Fatal("CLI does not identify its actual database")
	}
	result, _ := proxyCLIRun(t, m, ProxyCLICommand{Action: "add", Name: proxyCLIString(" Storage Caddy "), Address: proxyCLIString("192.0.2.99/24")}, 200)
	if len(m.state.Users) != 0 || len(result.Proxies) != 1 || result.Proxy == nil || !result.Proxy.Enabled || result.Proxy.Address != "192.0.2.0/24" || result.Proxy.Name != "Storage Caddy" {
		t.Fatal("CLI registration requires bootstrap or misses normal policy normalization")
	}
	m.verifyAdmin = func(context.Context, string, string) (string, error) { return "linux:uid:1234", nil }
	if w := bootstrapCall(m, "/auth/setup-os", loginInput{Login: "admin", Password: "OS-admin-password"}); w.Code != 200 {
		t.Fatalf("bootstrap after CLI registration: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(path + ".setup-token"); !os.IsNotExist(err) {
		t.Fatal("bootstrap credential not retired")
	}
	loaded, err := New(m.db, nil, m.next, nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.proxyCLIKey != key {
		t.Fatal("bootstrap or restart replaced persistent CLI key")
	}
	result, _ = proxyCLIRun(t, loaded, ProxyCLICommand{Action: "list"}, 200)
	if len(result.Proxies) != 1 || result.Proxies[0].Address != "192.0.2.0/24" || result.Proxy != nil {
		t.Fatal("saved CLI proxy missing after restart")
	}
}

func TestProxyCLIMutationsShareWebPolicyAndApplyImmediately(t *testing.T) {
	t.Setenv("SPAWNPOINT_TRUST_LOOPBACK_PROXY", "")
	m, _, _ := sessionFixture(t)
	m.runner = &processOrderRunner{}
	p, cookie := sessionIssue(t, m, false, nil)
	peer := "192.0.2.10:40000"
	if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatal("unregistered remote proxy already trusted")
	}
	result, _ := proxyCLIRun(t, m, ProxyCLICommand{Action: "add", Name: proxyCLIString("Caddy"), Address: proxyCLIString("::ffff:192.0.2.10/128")}, 200)
	proxy := *result.Proxy
	if proxy.Address != "192.0.2.10" || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) == nil {
		t.Fatal("CLI addition did not immediately enable normal proxy transport")
	}
	snapshot, err := m.snapshot(p)
	if err != nil {
		t.Fatal(err)
	}
	webProxies := snapshot["db"].(map[string]any)["trustedProxies"].([]TrustedProxy)
	if len(webProxies) != 1 || webProxies[0] != proxy || result.LoopbackMode != "auto" {
		t.Fatal("CLI and GUI use different policy state")
	}
	result, _ = proxyCLIRun(t, m, ProxyCLICommand{Action: "update", ID: proxy.ID, Name: proxyCLIString("Renamed Caddy")}, 200)
	if result.Proxy.Name != "Renamed Caddy" || result.Proxy.Address != proxy.Address || !result.Proxy.Enabled {
		t.Fatal("update did not preserve omitted fields")
	}
	result, _ = proxyCLIRun(t, m, ProxyCLICommand{Action: "disable", MatchAddress: "192.0.2.10/32"}, 200)
	if result.Proxy.Enabled || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatal("CLI disable did not immediately revoke transport trust")
	}
	proxy = *result.Proxy
	proxy.Enabled = true
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &proxy}
	if w := sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 {
		t.Fatalf("web change after CLI: %d %s", w.Code, w.Body.String())
	}
	result, _ = proxyCLIRun(t, m, ProxyCLICommand{Action: "list"}, 200)
	if len(result.Proxies) != 1 || !result.Proxies[0].Enabled {
		t.Fatal("CLI list did not observe web mutation")
	}
	result, _ = proxyCLIRun(t, m, ProxyCLICommand{Action: "remove", ID: proxy.ID}, 200)
	if len(result.Proxies) != 0 || result.Proxy == nil || result.Proxy.ID != proxy.ID || sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", peer, cookie, "", nil)) != nil {
		t.Fatal("CLI removal did not immediately revoke transport trust")
	}
	var count int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM access_audit WHERE actor='local-cli' AND action LIKE '신뢰 프록시 %' AND detail LIKE '서버 로컬 CLI · %'").Scan(&count); err != nil || count != 4 {
		t.Fatalf("CLI audit actor/action missing: count=%d err=%v", count, err)
	}
}

func TestProxyCLIRejectsRemoteForwardedBrowserAndCredentialRequests(t *testing.T) {
	m, _ := bootstrapFixture(t)
	command := proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "list"})
	cases := []struct {
		name string
		edit func(*http.Request)
	}{
		{"remote", func(r *http.Request) { r.RemoteAddr = "192.0.2.10:41000" }},
		{"bare peer", func(r *http.Request) { r.RemoteAddr = "127.0.0.1" }},
		{"named peer", func(r *http.Request) { r.RemoteAddr = "localhost:41000" }},
		{"remote Host", func(r *http.Request) { r.Host = "spawnpoint.pi" }},
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "Origin", "Referer", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Cookie", "Authorization"} {
		for _, value := range []string{"", "spoofed"} {
			cases = append(cases, struct {
				name string
				edit func(*http.Request)
			}{name + "=" + value, func(r *http.Request) { r.Header[strings.ToLower(name)] = []string{value} }})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, req := range []*http.Request{
				proxyCLIRequest("GET", "/auth/proxy-cli-info?nonce="+strings.Repeat("ab", 32), nil),
				proxyCLIRequest("POST", "/auth/proxy-cli", command),
			} {
				tc.edit(req)
				w := proxyCLICall(m, req)
				if w.Code != 403 || strings.Contains(w.Body.String(), m.proxyCLIPath) {
					t.Fatalf("forbidden transport entered local CLI: %d %s", w.Code, w.Body.String())
				}
			}
		})
	}
	// Rejected transports must not consume an otherwise valid command.
	r := proxyCLIRequest("POST", "/auth/proxy-cli", command)
	r.RemoteAddr, r.Host = "[::1]:41000", "[::1]:7527"
	if w := proxyCLICall(m, r); w.Code != 200 {
		t.Fatalf("direct IPv6 loopback denied: %d %s", w.Code, w.Body.String())
	}
	proxyCLIRun(t, m, ProxyCLICommand{Action: "add", Name: proxyCLIString("Trusted proxy"), Address: proxyCLIString("192.0.2.10")}, 200)
	r = proxyCLIRequest("GET", "/auth/proxy-cli-info?nonce="+strings.Repeat("ab", 32), nil)
	r.RemoteAddr = "192.0.2.10:41000"
	if w := proxyCLICall(m, r); w.Code != 403 {
		t.Fatal("registered proxy inherited local administration authority")
	}
}

func TestProxyCLIProofBindsEveryOperationFieldAndCannotReplay(t *testing.T) {
	m, _ := bootstrapFixture(t)
	info := proxyCLIHandshake(t, m)
	command := proxyCLISign(m, info, ProxyCLICommand{Action: "add", Name: proxyCLIString("Caddy"), Address: proxyCLIString("192.0.2.10"), Enabled: proxyCLIBool(true)})
	changes := []struct {
		name string
		edit func(*ProxyCLICommand)
	}{
		{"action", func(c *ProxyCLICommand) { c.Action = "remove" }},
		{"id", func(c *ProxyCLICommand) { c.ID = "another-proxy" }},
		{"selector", func(c *ProxyCLICommand) { c.MatchAddress = "192.0.2.11" }},
		{"name", func(c *ProxyCLICommand) { c.Name = proxyCLIString("changed") }},
		{"address", func(c *ProxyCLICommand) { c.Address = proxyCLIString("192.0.2.11") }},
		{"enabled", func(c *ProxyCLICommand) { c.Enabled = proxyCLIBool(false) }},
		{"nonce", func(c *ProxyCLICommand) { c.Nonce = strings.Repeat("ef", 32) }},
		{"challenge", func(c *ProxyCLICommand) { c.Challenge = strings.Repeat("ef", 32) }},
		{"revision", func(c *ProxyCLICommand) { c.Revision++ }},
		{"server domain", func(c *ProxyCLICommand) { c.Proof = info.Proof }},
		{"bootstrap domain", func(c *ProxyCLICommand) { c.Proof = SetupServerProof(m.proxyCLIKey, info.Nonce) }},
		{"missing proof", func(c *ProxyCLICommand) { c.Proof = "" }},
	}
	for _, tc := range changes {
		t.Run(tc.name, func(t *testing.T) {
			changed := command
			tc.edit(&changed)
			if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", changed)); w.Code != 403 {
				t.Fatalf("modified signed command accepted: %d %s", w.Code, w.Body.String())
			}
		})
	}
	if len(m.state.TrustedProxies) != 0 || m.revision != info.Revision {
		t.Fatal("invalid proof changed policy")
	}
	if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != 200 {
		t.Fatalf("invalid proofs consumed valid command: %d %s", w.Code, w.Body.String())
	}
	if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != 403 {
		t.Fatal("successful command replay accepted")
	}
	unsigned := ProxyCLICommand{Action: "list"}
	if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", unsigned)); w.Code != 403 {
		t.Fatal("unsigned CLI list exposed policy")
	}
}

func TestProxyCLIChallengeExpiryCapacityAndRestart(t *testing.T) {
	m, path, now := sessionFixture(t)
	first := proxyCLIHandshake(t, m)
	command := proxyCLISign(m, first, ProxyCLICommand{Action: "list"})
	for i := 1; i < maxProxyCLIChallenges; i++ {
		info := proxyCLIHandshake(t, m)
		if info.Challenge == first.Challenge {
			t.Fatal("server reused a challenge")
		}
	}
	r := proxyCLIRequest("GET", "/auth/proxy-cli-info?nonce="+strings.Repeat("ab", 32), nil)
	if w := proxyCLICall(m, r); w.Code != 429 || len(m.proxyCLIChallenges) != maxProxyCLIChallenges {
		t.Fatal("challenge storage is not bounded")
	}
	*now = now.Add(proxyCLIChallengeTTL)
	if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != 403 {
		t.Fatal("expired challenge accepted at expiry boundary")
	}
	current := proxyCLIHandshake(t, m)
	if len(m.proxyCLIChallenges) != 1 {
		t.Fatal("expired challenges not pruned")
	}
	loaded, err := New(m.db, m.runner, m.next, nil, path)
	if err != nil {
		t.Fatal(err)
	}
	loaded.now = m.now
	command = proxyCLISign(m, current, ProxyCLICommand{Action: "list"})
	if w := proxyCLICall(loaded, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != 403 {
		t.Fatal("restart retained outstanding challenge")
	}
	proxyCLIRun(t, loaded, ProxyCLICommand{Action: "list"}, 200)
}

func TestProxyCLIValidationAndCanonicalSelectors(t *testing.T) {
	m, _ := bootstrapFixture(t)
	proxyCLIRun(t, m, ProxyCLICommand{Action: "add", Name: proxyCLIString("Caddy"), Address: proxyCLIString("192.0.2.0/24"), Enabled: proxyCLIBool(false)}, 200)
	before := m.revision
	for _, command := range []ProxyCLICommand{
		{Action: "add", Name: proxyCLIString("duplicate"), Address: proxyCLIString("192.0.2.99/24")},
		{Action: "add", Name: proxyCLIString("hostname"), Address: proxyCLIString("storage.local")},
		{Action: "add", Name: proxyCLIString("all"), Address: proxyCLIString("0.0.0.0/0")},
		{Action: "add", Name: proxyCLIString("loopback"), Address: proxyCLIString("127.0.0.1")},
		{Action: "add", Name: proxyCLIString("missing address")},
		{Action: "update", MatchAddress: "192.0.2.0/24"},
		{Action: "update", MatchAddress: "192.0.2.0/24", ID: "ambiguous", Name: proxyCLIString("no")},
		{Action: "disable", MatchAddress: "192.0.2.10"}, // no CIDR membership selector
		{Action: "enable", MatchAddress: "192.0.2.0/24", Name: proxyCLIString("unexpected")},
		{Action: "remove"},
		{Action: "list", Enabled: proxyCLIBool(false)},
		{Action: "anything-else"},
	} {
		proxyCLIRun(t, m, command, 400)
	}
	if m.revision != before || len(m.proxyPeers) != 0 {
		t.Fatal("rejected CLI input changed live policy")
	}
	result, _ := proxyCLIRun(t, m, ProxyCLICommand{Action: "enable", MatchAddress: "192.0.2.123/24"}, 200)
	if result.Proxy == nil || !result.Proxy.Enabled || result.Proxy.Address != "192.0.2.0/24" || len(m.proxyPeers) != 1 {
		t.Fatal("canonical CIDR selector did not enable existing proxy")
	}
	// A valid signed but semantically invalid operation still only gets one try.
	command := proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "remove"})
	for _, status := range []int{400, 403} {
		if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != status {
			t.Fatalf("invalid-operation challenge reuse: %d, want %d", w.Code, status)
		}
	}
}

func TestProxyCLIStaleGUIRevisionAndConcurrentChangesCannotOverwrite(t *testing.T) {
	m, _, _ := sessionFixture(t)
	p, cookie := sessionIssue(t, m, false, nil)
	command := proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "add", Name: proxyCLIString("CLI"), Address: proxyCLIString("192.0.2.10")})
	in := AdminInput{Action: "proxy.upsert", Revision: m.revision, Proxy: &TrustedProxy{Name: "Web", Address: "192.0.2.20", Enabled: true}}
	if w := sessionCall(m, "POST", "/api/access/admin", cookie, p.CSRF, in); w.Code != 200 {
		t.Fatalf("web mutation: %d %s", w.Code, w.Body.String())
	}
	for _, status := range []int{409, 403} {
		if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != status {
			t.Fatalf("stale CLI mutation/replay: %d, want %d", w.Code, status)
		}
	}
	if len(m.state.TrustedProxies) != 1 || m.state.TrustedProxies[0].Name != "Web" {
		t.Fatal("stale CLI request overwrote web mutation")
	}
	commands := []ProxyCLICommand{
		proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "add", Name: proxyCLIString("First"), Address: proxyCLIString("192.0.2.30")}),
		proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "add", Name: proxyCLIString("Second"), Address: proxyCLIString("192.0.2.40")}),
	}
	var wg sync.WaitGroup
	statuses := make(chan int, len(commands))
	for _, command := range commands {
		wg.Add(1)
		go func(command ProxyCLICommand) {
			defer wg.Done()
			statuses <- proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)).Code
		}(command)
	}
	wg.Wait()
	close(statuses)
	seen := map[int]int{}
	for status := range statuses {
		seen[status]++
	}
	if seen[200] != 1 || seen[409] != 1 || len(m.state.TrustedProxies) != 2 {
		t.Fatalf("concurrent CLI writes lost policy: statuses=%v", seen)
	}
}

func TestProxyCLIFailedCommitRollsBackPolicyAuditAndLiveTrust(t *testing.T) {
	for _, failure := range []string{"policy", "audit"} {
		t.Run(failure, func(t *testing.T) {
			m, _, _ := sessionFixture(t)
			_, cookie := sessionIssue(t, m, false, nil)
			trigger := "CREATE TRIGGER reject_proxy_cli BEFORE UPDATE ON access_state BEGIN SELECT RAISE(FAIL, 'test policy failure'); END"
			if failure == "audit" {
				trigger = "CREATE TRIGGER reject_proxy_cli BEFORE INSERT ON access_audit BEGIN SELECT RAISE(FAIL, 'test audit failure'); END"
			}
			if _, err := m.db.Exec(trigger); err != nil {
				t.Fatal(err)
			}
			before := m.revision
			command := proxyCLISign(m, proxyCLIHandshake(t, m), ProxyCLICommand{Action: "add", Name: proxyCLIString("Caddy"), Address: proxyCLIString("192.0.2.10")})
			for _, status := range []int{503, 403} {
				if w := proxyCLICall(m, proxyCLIRequest("POST", "/auth/proxy-cli", command)); w.Code != status {
					t.Fatalf("failed commit/replay: %d, want %d %s", w.Code, status, w.Body.String())
				}
			}
			var revision int64
			var raw string
			if err := m.db.QueryRow("SELECT revision, document FROM access_state WHERE id=1").Scan(&revision, &raw); err != nil {
				t.Fatal(err)
			}
			var saved State
			if err := json.Unmarshal([]byte(raw), &saved); err != nil {
				t.Fatal(err)
			}
			if revision != before || m.revision != before || len(saved.TrustedProxies) != 0 || len(m.state.TrustedProxies) != 0 || len(m.proxyPeers) != 0 {
				t.Fatal("failed CLI save changed persisted or live trust")
			}
			if sessionUser(t, remoteProxyCall(m, "GET", "/auth/me", "192.0.2.10:41000", cookie, "", nil)) != nil {
				t.Fatal("failed CLI save accepted remote proxy session")
			}
			var audits int
			if err := m.db.QueryRow("SELECT COUNT(*) FROM access_audit WHERE actor='local-cli'").Scan(&audits); err != nil || audits != 0 {
				t.Fatal("failed transaction left a success audit")
			}
		})
	}
}

func TestProxyCLIKeyFailureDisablesOnlyCLIWithoutReplacingCredential(t *testing.T) {
	for _, invalid := range []string{"malformed", "oversized", "directory", "symlink", "public permissions"} {
		t.Run(invalid, func(t *testing.T) {
			if runtime.GOOS == "windows" && (invalid == "symlink" || invalid == "public permissions") {
				t.Skip("POSIX file-protection test")
			}
			m, path := bootstrapFixture(t)
			keyPath := m.proxyCLIPath
			if err := os.Remove(keyPath); err != nil {
				t.Fatal(err)
			}
			var err error
			switch invalid {
			case "malformed":
				err = os.WriteFile(keyPath, []byte("invalid-protected-file\n"), 0600)
			case "oversized":
				err = os.WriteFile(keyPath, []byte(strings.Repeat("x", 257)), 0600)
			case "directory":
				err = os.Mkdir(keyPath, 0700)
			case "symlink":
				err = os.Symlink(m.setupPath, keyPath)
			case "public permissions":
				err = os.WriteFile(keyPath, []byte(m.proxyCLIKey+"\n"), 0644)
				if err == nil {
					err = os.Chmod(keyPath, 0644)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			original, _ := os.Lstat(keyPath)
			loaded, err := New(m.db, nil, m.next, []byte("normal UI"), path)
			if err != nil || loaded.proxyCLIKey != "" || loaded.proxyCLIError == "" {
				t.Fatalf("bad optional key stopped server or retained authority: %v", err)
			}
			if w := proxyCLICall(loaded, proxyCLIRequest("GET", "/", nil)); w.Code != 200 || w.Body.String() != "normal UI" {
				t.Fatal("optional CLI key problem broke web UI")
			}
			if w := proxyCLICall(loaded, proxyCLIRequest("GET", "/auth/proxy-cli-info?nonce="+strings.Repeat("ab", 32), nil)); w.Code != 503 {
				t.Fatal("bad local CLI key did not fail closed")
			}
			after, err := os.Lstat(keyPath)
			if err != nil || !os.SameFile(original, after) || original.Size() != after.Size() {
				t.Fatal("malformed existing credential was silently replaced")
			}
		})
	}
}

func TestProxyCLIServerProofCoversAllMetadata(t *testing.T) {
	m, _ := bootstrapFixture(t)
	info := proxyCLIHandshake(t, m)
	changes := []func(*ProxyCLIInfo){
		func(i *ProxyCLIInfo) { i.KeyPath += ".other" },
		func(i *ProxyCLIInfo) { i.DBPath += ".other" },
		func(i *ProxyCLIInfo) { i.Nonce = strings.Repeat("ef", 32) },
		func(i *ProxyCLIInfo) { i.Challenge = strings.Repeat("ef", 32) },
		func(i *ProxyCLIInfo) { i.Revision++ },
		func(i *ProxyCLIInfo) { i.ExpiresAt += int64(time.Hour / time.Second) },
	}
	for _, change := range changes {
		changed := info
		change(&changed)
		if sameSecret(info.Proof, ProxyCLIServerProof(m.proxyCLIKey, changed)) {
			t.Fatal("server proof omitted mutable handshake metadata")
		}
	}
}
