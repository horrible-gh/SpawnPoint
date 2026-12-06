package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spawnpoint/internal/access"
	"spawnpoint/internal/config"
)

func proxyString(value string) *string { return &value }
func proxyBool(value bool) *bool       { return &value }

func TestProxyCommandParsing(t *testing.T) {
	t.Setenv(config.EnvPort, "9753")
	for _, tc := range []struct {
		name    string
		args    []string
		command access.ProxyCLICommand
		json    bool
	}{
		{"list", []string{"list"}, access.ProxyCLICommand{Action: "list"}, false},
		{"JSON list", []string{"list", "--json"}, access.ProxyCLICommand{Action: "list"}, true},
		{"add", []string{"add", "--name", " Storage ", "--address", "192.0.2.10"}, access.ProxyCLICommand{Action: "add", Name: proxyString("Storage"), Address: proxyString("192.0.2.10"), Enabled: proxyBool(true)}, false},
		{"disabled add", []string{"add", "--address", "2001:db8::/64", "--disabled", "--name", "IPv6"}, access.ProxyCLICommand{Action: "add", Name: proxyString("IPv6"), Address: proxyString("2001:db8::/64"), Enabled: proxyBool(false)}, false},
		{"rename preserves other fields", []string{"update", "--id", "proxy-1", "--name", "New name"}, access.ProxyCLICommand{Action: "update", ID: "proxy-1", Name: proxyString("New name")}, false},
		{"readdress preserves other fields", []string{"update", "--id", "proxy-1", "--address", "192.0.2.11"}, access.ProxyCLICommand{Action: "update", ID: "proxy-1", Address: proxyString("192.0.2.11")}, false},
		{"enable by ID", []string{"enable", "--id", "proxy-1"}, access.ProxyCLICommand{Action: "enable", ID: "proxy-1"}, false},
		{"disable by address", []string{"disable", "--address", "192.0.2.10"}, access.ProxyCLICommand{Action: "disable", MatchAddress: "192.0.2.10"}, false},
		{"remove by address", []string{"remove", "--address", "192.0.2.0/24"}, access.ProxyCLICommand{Action: "remove", MatchAddress: "192.0.2.0/24"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invocation, err := parseProxyCommand(tc.args, io.Discard, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(invocation.command, tc.command) || invocation.json != tc.json {
				t.Fatalf("parsed %#v, expected %#v (JSON %t)", invocation.command, tc.command, tc.json)
			}
			if invocation.target.String() != "http://127.0.0.1:9753" {
				t.Fatalf("did not use listener port: %s", invocation.target)
			}
		})
	}
	invocation, err := parseProxyCommand([]string{"list", "--url", "http://localhost:8765"}, io.Discard, io.Discard)
	if err != nil || invocation.target.String() != "http://127.0.0.1:8765" {
		t.Fatalf("explicit local port was not normalized without DNS: %v, %#v", err, invocation.target)
	}
}

func TestProxyCommandRejectsAmbiguousOrRemoteInput(t *testing.T) {
	for _, args := range [][]string{
		{"unknown"}, {"list", "unexpected"}, {"list", "--address", "192.0.2.10"},
		{"add", "--name", "Storage"}, {"add", "--name", " ", "--address", "192.0.2.10"},
		{"add", "--name", "Storage", "--address", "192.0.2.10", "--json"},
		{"update", "--id", "proxy-1"}, {"update", "--name", "Storage"},
		{"update", "--id", "proxy-1", "--name", ""}, {"update", "--id", "proxy-1", "--address", " "},
		{"enable"}, {"disable", "--id", "proxy-1", "--address", "192.0.2.10"},
		{"remove", "--name", "Storage"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := parseProxyCommand(args, io.Discard, io.Discard); err == nil {
				t.Fatal("accepted invalid command")
			}
		})
	}
	for _, target := range []string{"http://192.0.2.10:7527", "http://outpost.local:7527", "http://localhost.evil.test", "http://admin:password@127.0.0.1:7527", "http://127.0.0.1:7527/path", "http://127.0.0.1:7527?next=remote", "http://127.0.0.1:7527#fragment", "file:///tmp/key"} {
		t.Run(target, func(t *testing.T) {
			if _, err := parseProxyCommand([]string{"list", "--url", target}, io.Discard, io.Discard); err == nil {
				t.Fatal("accepted non-local or ambiguous URL")
			}
		})
	}
}

func TestProxyHelpDoesNotRequireElevationOrServer(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"--help"}, {"add", "--help"}, {"list", "-h"}} {
		var out bytes.Buffer
		if err := runProxyCommand(args, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "--address") || !strings.Contains(out.String(), "sudo") {
			t.Fatalf("missing usable help: %q", out.String())
		}
	}
	if _, err := parseProxyCommand([]string{"--help"}, io.Discard, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help parser error: %v", err)
	}
}

func TestProxyRequiresElevationBeforeEvenListing(t *testing.T) {
	if requireSetupAdmin() == nil {
		t.Skip("requires a non-elevated process to exercise OS privilege rejection")
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "must not connect", 500)
	}))
	defer server.Close()
	err := runProxyCommand([]string{"list", "--url", server.URL}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "프록시") || requests.Load() != 0 {
		t.Fatalf("privilege failure must precede all network operations: error %v, requests %d", err, requests.Load())
	}
}

func proxyTestKey(t *testing.T) (string, string) {
	t.Helper()
	secret := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))
	dbPath := filepath.Join(t.TempDir(), "running-service.db")
	if err := os.WriteFile(dbPath+".local-admin-key", []byte(secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return dbPath, secret
}

func proxyTestInfo(dbPath, secret, nonce string) access.ProxyCLIInfo {
	info := access.ProxyCLIInfo{DBPath: dbPath, KeyPath: dbPath + ".local-admin-key", Nonce: nonce, Challenge: strings.Repeat("12", 32), Revision: 7, ExpiresAt: time.Now().Add(time.Minute).Unix()}
	info.Proof = access.ProxyCLIServerProof(secret, info)
	return info
}

func proxyTestInvocation(t *testing.T, args []string, serverURL string) proxyInvocation {
	t.Helper()
	args = append(append([]string{}, args...), "--url", serverURL)
	invocation, err := parseProxyCommand(args, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return invocation
}

func TestProxyClientSignsEachOperationAndUsesRunningServiceKey(t *testing.T) {
	for _, args := range [][]string{
		{"list", "--json"}, {"list"},
		{"add", "--name", "Storage", "--address", "192.0.2.10"},
		{"update", "--id", "proxy-1", "--name", "Renamed"},
		{"enable", "--id", "proxy-1"}, {"disable", "--address", "192.0.2.10"}, {"remove", "--id", "proxy-1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dbPath, secret := proxyTestKey(t)
			commands := make(chan access.ProxyCLICommand, 2)
			var issuedNonce atomic.Value
			var discoveries atomic.Int32
			entry := access.TrustedProxy{ID: "proxy-1", Name: "Storage", Address: "192.0.2.10", Enabled: true}
			result := access.ProxyCLIResult{OK: true, Revision: 8, Proxies: []access.TrustedProxy{entry}, LoopbackMode: "auto"}
			if args[0] != "list" {
				result.Proxy = &entry
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/auth/proxy-cli-info":
					discoveries.Add(1)
					nonce := r.URL.Query().Get("nonce")
					if r.Method != http.MethodGet || !validProxyNonce(nonce) {
						t.Error("missing fresh GET nonce")
					}
					issuedNonce.Store(nonce)
					json.NewEncoder(w).Encode(proxyTestInfo(dbPath, secret, nonce))
				case "/auth/proxy-cli":
					if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
						t.Error("wrong command method or content type")
					}
					raw, _ := io.ReadAll(io.LimitReader(r.Body, 65536))
					if bytes.Contains(raw, []byte(secret)) {
						t.Error("raw local secret was transmitted")
					}
					var command access.ProxyCLICommand
					if err := json.Unmarshal(raw, &command); err != nil {
						t.Error(err)
					}
					if command.Proof != access.ProxyCLICommandProof(secret, command) || command.Nonce != issuedNonce.Load() || command.Challenge != strings.Repeat("12", 32) || command.Revision != 7 {
						t.Error("command was not bound to discovered service, nonce, challenge and revision")
					}
					commands <- command
					json.NewEncoder(w).Encode(result)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			invocation := proxyTestInvocation(t, args, server.URL)
			var out bytes.Buffer
			if err := executeProxyCommand(invocation, &out); err != nil {
				t.Fatal(err)
			}
			if discoveries.Load() != 1 || len(commands) != 1 {
				t.Fatalf("unexpected handshake count: discoveries %d commands %d", discoveries.Load(), len(commands))
			}
			command := <-commands
			command.Nonce, command.Challenge, command.Proof, command.Revision = "", "", "", 0
			if !reflect.DeepEqual(command, invocation.command) {
				t.Fatalf("operation changed on wire: %#v != %#v", command, invocation.command)
			}
			if invocation.json {
				var decoded access.ProxyCLIResult
				if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || !reflect.DeepEqual(decoded, result) {
					t.Fatalf("invalid script output: %q, %v", out.String(), err)
				}
			} else if !strings.Contains(out.String(), "192.0.2.10") || !strings.Contains(out.String(), "proxy-1") {
				t.Fatalf("missing actionable output: %q", out.String())
			}
		})
	}
}

func TestProxyClientDoesNotSendCommandsBeforeServerAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*access.ProxyCLIInfo)
		key    string
	}{
		{name: "bad proof", mutate: func(i *access.ProxyCLIInfo) { i.Proof = strings.Repeat("0", 64) }},
		{name: "wrong nonce", mutate: func(i *access.ProxyCLIInfo) { i.Nonce = strings.Repeat("34", 32) }},
		{name: "invalid challenge", mutate: func(i *access.ProxyCLIInfo) { i.Challenge = "short" }},
		{name: "expired challenge", mutate: func(i *access.ProxyCLIInfo) { i.ExpiresAt = time.Now().Add(-time.Minute).Unix() }},
		{name: "missing revision", mutate: func(i *access.ProxyCLIInfo) { i.Revision = 0 }},
		{name: "relative path", mutate: func(i *access.ProxyCLIInfo) { i.DBPath, i.KeyPath = "guess.db", "guess.db.local-admin-key" }},
		{name: "wrong key path", mutate: func(i *access.ProxyCLIInfo) { i.KeyPath = i.DBPath + ".setup-token" }},
		{name: "invalid key", key: "not a service key"},
		{name: "oversized key", key: strings.Repeat("A", 300)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbPath, secret := proxyTestKey(t)
			if tc.key != "" {
				if err := os.WriteFile(dbPath+".local-admin-key", []byte(tc.key), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var commands atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/auth/proxy-cli-info" {
					info := proxyTestInfo(dbPath, secret, r.URL.Query().Get("nonce"))
					if tc.mutate != nil {
						tc.mutate(&info)
					}
					json.NewEncoder(w).Encode(info)
					return
				}
				commands.Add(1)
				http.Error(w, "must not reach command", 500)
			}))
			defer server.Close()
			err := executeProxyCommand(proxyTestInvocation(t, []string{"add", "--name", "Storage", "--address", "192.0.2.10"}, server.URL), io.Discard)
			if err == nil || commands.Load() != 0 {
				t.Fatalf("unauthenticated server received command: error %v, commands %d", err, commands.Load())
			}
		})
	}
}

func TestProxyClientNeverFollowsRedirects(t *testing.T) {
	for _, redirectedPath := range []string{"/auth/proxy-cli-info", "/auth/proxy-cli"} {
		t.Run(redirectedPath, func(t *testing.T) {
			dbPath, secret := proxyTestKey(t)
			var redirectedRequests atomic.Int32
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				redirectedRequests.Add(1)
			}))
			defer destination.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == redirectedPath {
					http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
					return
				}
				json.NewEncoder(w).Encode(proxyTestInfo(dbPath, secret, r.URL.Query().Get("nonce")))
			}))
			defer server.Close()
			err := executeProxyCommand(proxyTestInvocation(t, []string{"list"}, server.URL), io.Discard)
			if err == nil || !strings.Contains(err.Error(), "리다이렉트") || redirectedRequests.Load() != 0 {
				t.Fatalf("redirect not safely refused: error %v, destination requests %d", err, redirectedRequests.Load())
			}
		})
	}
}

func TestProxyClientDoesNotRetryStaleMutation(t *testing.T) {
	dbPath, secret := proxyTestKey(t)
	var discoveries, commands atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/proxy-cli-info" {
			discoveries.Add(1)
			json.NewEncoder(w).Encode(proxyTestInfo(dbPath, secret, r.URL.Query().Get("nonce")))
			return
		}
		commands.Add(1)
		http.Error(w, `{"ok":false,"error":{"code":"conflict","message":"changed"}}`, http.StatusConflict)
	}))
	defer server.Close()
	err := executeProxyCommand(proxyTestInvocation(t, []string{"disable", "--id", "proxy-1"}, server.URL), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "proxy list") || discoveries.Load() != 1 || commands.Load() != 1 {
		t.Fatalf("stale mutation must stop without replay: error %v, discoveries %d commands %d", err, discoveries.Load(), commands.Load())
	}
}

func TestProxyResponseFailureGuidanceAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"old service", 404, "not found", "서비스부터 업데이트"},
		{"key unavailable", 503, `{"ok":false,"error":{"code":"unavailable","message":"key unavailable"}}`, "key unavailable"},
		{"authentication", 403, `{"ok":false,"error":{"code":"forbidden","message":"bad proof"}}`, "bad proof"},
		{"invalid JSON", 200, "<html></html>", "응답 형식"},
		{"trailing JSON", 200, "{}{}", "응답 형식"},
		{"too large", 200, strings.Repeat(" ", (256<<10)+1), "응답을 읽지"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}
			var result proxyCLIResult
			if err := readProxyResponse(response, &result); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wrong guidance: %v", err)
			}
		})
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	err := executeProxyCommand(proxyTestInvocation(t, []string{"list"}, server.URL), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "서버를 시작하거나 --url") {
		t.Fatalf("missing unavailable-server guidance: %v", err)
	}
}

func TestProxyResponseAcceptsMaximumEscapedPolicy(t *testing.T) {
	// These are valid policy limits, not a generic oversized JSON fixture. HTML
	// escaping makes the full list larger than the previous 64 KiB response cap.
	expected := proxyCLIResult{OK: true, Revision: 129, LoopbackMode: "auto"}
	for i := 0; i < 128; i++ {
		expected.Proxies = append(expected.Proxies, access.TrustedProxy{
			ID: fmt.Sprintf("proxy-%03d", i), Name: strings.Repeat("<", 128),
			Address: fmt.Sprintf("192.0.2.%d", i+1), Enabled: true,
		})
	}
	// Mutation responses contain the selected entry as well as the full list.
	expected.Proxy = &expected.Proxies[len(expected.Proxies)-1]
	raw, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= 65536 {
		t.Fatalf("fixture does not exercise escaped policy size: %d bytes", len(raw))
	}
	var actual proxyCLIResult
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(raw))}
	if err := readProxyResponse(response, &actual); err != nil {
		t.Fatalf("rejected valid maximum policy (%d bytes): %v", len(raw), err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatal("maximum policy response was truncated or changed")
	}

	// Keep a finite response boundary while accepting a body exactly at it.
	response = &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", (256<<10)-2) + "{}"))}
	if err := readProxyResponse(response, &actual); err != nil {
		t.Fatalf("rejected response at size boundary: %v", err)
	}
}

func TestProxyTableQuotesNamesWithoutTerminalControls(t *testing.T) {
	result := proxyCLIResult{OK: true, Revision: 4, LoopbackMode: "auto", Proxies: []access.TrustedProxy{{ID: "proxy-1", Name: "Storage\n\x1b[31m", Address: "192.0.2.10", Enabled: false}}}
	var out bytes.Buffer
	if err := printProxyResult(proxyInvocation{command: access.ProxyCLICommand{Action: "list"}}, result, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), `"Storage\n\x1b[31m"`) || !strings.Contains(out.String(), "false") {
		t.Fatalf("unsafe or incomplete output: %q", out.String())
	}
}
