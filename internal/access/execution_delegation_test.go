package access

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spawnpoint/internal/runas"
	"spawnpoint/internal/runner"
)

func delegationFixture(t *testing.T, protected bool) (*Manager, string) {
	t.Helper()
	m, path := bootstrapFixture(t)
	s := managerFixture()
	s.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 3, Create: true, Remove: true}
	s.ProcessGroups = append(s.ProcessGroups, ProcessGroup{ID: "other", Name: "Other", Rules: map[string]Grant{}})
	meta := s.meta("p")
	meta.Protected = protected
	s.Processes["p"] = meta
	if err := m.commit(s, "test", "fixture", "p", ""); err != nil {
		t.Fatal(err)
	}
	m.runner = &groupEditRunner{info: runner.Info{ID: "p", Label: "worker", Cmd: "echo original", RunAs: &runas.Summary{Mode: "user", Username: "worker", HasPassword: true}}}
	return m, path
}

func delegationPrincipal(t *testing.T, m *Manager, owner string, token bool) Principal {
	t.Helper()
	if !token {
		p, err := m.issueSession(httptest.NewRecorder(), httptest.NewRequest("GET", "http://localhost/auth/me", nil), *m.state.user(owner), false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	tok := Token{ID: "delegate", Owner: owner, Version: 1, Scope: "pg-default", Level: 3, Expiry: m.now().Add(24 * time.Hour).Format("2006-01-02"), Hash: digest("delegate-test-token")}
	m.state.Tokens = append(m.state.Tokens, tok)
	return Principal{UserID: owner, Version: 1, Token: &tok}
}

func delegationEdit(m *Manager, p Principal, body map[string]any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("PUT", "http://localhost/processes/p", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m.editProcess(w, r, p, "p")
	return w
}

func TestExecutionIdentityDelegationEnforcesCurrentPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, owner, change string
		token, protected    bool
		want                int
	}{
		{"reference_session", "reference", "", false, false, 200},
		{"developer_session", "developer", "", false, false, 200},
		{"manager_token", "manager", "", true, false, 200},
		{"developer_token", "developer", "", true, false, 200},
		{"admin_token", "admin", "", true, false, 200},
		{"protected_session", "developer", "", false, true, 403},
		{"protected_admin_token", "admin", "", true, true, 403},
		{"viewer_role_ceiling", "viewer", "", false, false, 403},
		{"token_level_ceiling", "developer", "level", true, false, 403},
		{"token_scope", "developer", "scope", true, false, 403},
		{"revoked_token", "developer", "revoke", true, false, 403},
		{"policy_revoked", "developer", "grant", false, false, 403},
		{"reprotected", "developer", "protect", true, false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := delegationFixture(t, tc.protected)
			p := delegationPrincipal(t, m, tc.owner, tc.token)
			switch tc.change {
			case "level":
				p.Token.Level = 2
			case "scope":
				p.Token.Scope = "other"
			case "revoke":
				m.state.Tokens = nil
			case "grant":
				m.state.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 2}
			case "protect":
				meta := m.state.meta("p")
				meta.Protected = true
				m.state.Processes["p"] = meta
			}
			calls := 0
			m.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var in map[string]any
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Fatal(err)
				}
				for _, field := range []string{"run_as", "protected", "group_id"} {
					if _, exists := in[field]; exists {
						t.Errorf("delegated command unexpectedly contains %s", field)
					}
				}
				if !Managed(r) || !Authenticated(r) || in["cmd"] != "echo changed" {
					t.Fatal("incorrect downstream authorization/payload")
				}
				send(w, 200, map[string]any{"ok": true, "persisted": true, "process": map[string]any{"id": "p", "run_as": m.runner.List()[0].RunAs, "env": map[string]string{"MODE": "new"}}})
			})
			w := delegationEdit(m, p, map[string]any{"cmd": "echo changed", "env": map[string]string{"MODE": "new"}})
			if w.Code != tc.want || (calls == 1) != (tc.want == 200) {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
			}
			if tc.want == 200 {
				var out struct {
					Process struct {
						Protected    bool              `json:"protected"`
						Capabilities Capabilities      `json:"capabilities"`
						Env          map[string]string `json:"env"`
						RunAs        runas.Summary     `json:"run_as"`
					} `json:"process"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if out.Process.Protected || !out.Process.Capabilities.Edit || out.Process.Env["MODE"] != "new" || out.Process.RunAs.Username != "worker" {
					t.Fatalf("incorrect delegated response: %s", w.Body.String())
				}
			}
		})
	}
}

func TestDelegatedEditorCannotChangeAuthorizationOrCredential(t *testing.T) {
	for _, token := range []bool{false, true} {
		for _, restricted := range []map[string]any{
			{"run_as": map[string]string{"mode": "service"}},
			{"run_as": map[string]string{"mode": "user", "username": "worker"}},
			{"run_as": map[string]string{"mode": "user", "username": "another", "password": "new-password"}},
			{"protected": false},
			{"protected": true},
			{"group_id": "other"},
		} {
			m, _ := delegationFixture(t, false)
			p := delegationPrincipal(t, m, "manager", token)
			m.next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("restricted change reached the runner") })
			restricted["cmd"] = "echo changed"
			if w := delegationEdit(m, p, restricted); w.Code != 403 {
				t.Fatalf("token=%t allowed restricted input %v: %d %s", token, restricted, w.Code, w.Body.String())
			}
		}
	}
}

func TestLegacyExecutionProtectionRequiresExplicitOptInOnce(t *testing.T) {
	m, path := delegationFixture(t, false)
	legacy, err := cloneState(m.state)
	if err != nil {
		t.Fatal(err)
	}
	legacy.ProtectionVersion = 0
	legacy.Processes["ordinary"] = ProcessMeta{PG: "pg-default", Overrides: map[string]Grant{}}
	if !legacy.processProtected("p", true) || legacy.processProtected("ordinary", false) {
		t.Fatal("legacy policy did not fail closed for execution identities")
	}
	if err = m.commit(legacy, "test", "legacy", "p", ""); err != nil {
		t.Fatal(err)
	}
	revision := m.revision
	loaded, err := New(m.db, m.runner, http.NotFoundHandler(), nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.revision != revision+1 || loaded.state.ProtectionVersion != protectionVersion || !loaded.state.meta("p").Protected || loaded.state.meta("ordinary").Protected {
		t.Fatal("upgrade changed prior effective access or missed the marker")
	}
	if evaluate(&loaded.state, loaded.state.user("developer"), "p", true).Edit {
		t.Fatal("upgrade silently delegated a stored execution account")
	}
	p := delegationPrincipal(t, loaded, "admin", false)
	no := false
	b, _ := json.Marshal(AdminInput{Action: "process.meta", Revision: loaded.revision, ID: "p", Protected: &no})
	r := httptest.NewRequest("POST", "http://localhost/api/access/admin", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	loaded.adminAction(w, r, p, false)
	if w.Code != 200 {
		t.Fatalf("explicit unprotection failed: %s", w.Body.String())
	}
	revision = loaded.revision
	reopened, err := New(m.db, m.runner, http.NotFoundHandler(), nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.revision != revision || reopened.state.meta("p").Protected || !evaluate(&reopened.state, reopened.state.user("developer"), "p", true).Edit {
		t.Fatal("restart reapplied implicit protection or lost the explicit delegation")
	}
}

func TestLegacyProtectionMigrationFailureRefusesStartup(t *testing.T) {
	m, path := delegationFixture(t, false)
	m.state.ProtectionVersion = 0
	if err := m.commit(m.state, "test", "legacy", "p", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec("CREATE TRIGGER reject_protection_upgrade BEFORE UPDATE ON access_state BEGIN SELECT RAISE(FAIL, 'test policy failure'); END"); err != nil {
		t.Fatal(err)
	}
	if loaded, err := New(m.db, m.runner, http.NotFoundHandler(), nil, path); err == nil || loaded != nil {
		t.Fatal("server started without persisting legacy credential protection")
	}
}

func TestAddingExecutionIdentityProtectsBeforeRunnerMutation(t *testing.T) {
	for _, reject := range []bool{false, true} {
		m, path := delegationFixture(t, false)
		m.runner.(*groupEditRunner).info.RunAs = nil
		p := delegationPrincipal(t, m, "admin", false)
		if reject {
			if _, err := m.db.Exec("CREATE TRIGGER reject_protection BEFORE UPDATE ON access_state BEGIN SELECT RAISE(FAIL, 'test policy failure'); END"); err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		m.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if !m.state.meta("p").Protected {
				t.Fatal("identity changed before protection was saved")
			}
			// A later command failure must leave the conservative protection in place.
			send(w, 400, map[string]any{"ok": false})
		})
		w := delegationEdit(m, p, map[string]any{"cmd": "echo changed", "run_as": map[string]string{"mode": "user", "username": "worker", "password": "test-only"}})
		if reject {
			if w.Code != 503 || calls != 0 || m.state.meta("p").Protected {
				t.Fatalf("failed policy save reached runner: %d calls=%d", w.Code, calls)
			}
		} else {
			if w.Code != 400 || calls != 1 || !m.state.meta("p").Protected {
				t.Fatalf("command failure lost protection: %d calls=%d", w.Code, calls)
			}
			loaded, err := New(m.db, m.runner, http.NotFoundHandler(), nil, path)
			if err != nil || !loaded.state.meta("p").Protected {
				t.Fatal("protection was not durable before credential change")
			}
		}
	}
}

func TestEditorUnprotectionRequiresRecentAuthentication(t *testing.T) {
	m, _ := delegationFixture(t, true)
	p := delegationPrincipal(t, m, "admin", false)
	p.AuthAt = m.now().Unix() - 601
	m.next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("command saved before reauthentication") })
	w := delegationEdit(m, p, map[string]any{"cmd": "echo changed", "protected": false})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "reauth_required") || !m.state.meta("p").Protected {
		t.Fatalf("unprotection bypassed reauthentication: %d %s", w.Code, w.Body.String())
	}
}

type delegationCreateRunner struct{ groupEditRunner }

func (r *delegationCreateRunner) RegisterIdentity(label, cmd string, cwd *string, env map[string]string, input runas.Input, start bool, auto ...bool) (runner.Info, bool, error) {
	if start {
		panic("create must persist policy before execution")
	}
	r.info = runner.Info{ID: "created", Label: label, Cmd: cmd, Cwd: cwd, Env: env, RunAs: &runas.Summary{Mode: input.Mode, Username: input.Username, HasPassword: true}}
	return r.info, true, nil
}

func TestExecutionIdentityProtectionDefaultsAndExplicitChoice(t *testing.T) {
	for _, method := range []string{"POST", "PUT"} {
		for _, choice := range []string{"default", "protected", "delegated"} {
			t.Run(method+"/"+choice, func(t *testing.T) {
				m, _ := delegationFixture(t, false)
				p := delegationPrincipal(t, m, "admin", false)
				runner := &delegationCreateRunner{}
				runner.info.ID = "p" // Initially uses the service account.
				m.runner = runner
				body := map[string]any{"cmd": "echo new", "start": false, "run_as": map[string]string{"mode": "user", "username": "worker", "password": "test-only"}}
				if choice != "default" {
					body["protected"] = choice == "protected"
				}
				wantProtected := choice != "delegated"
				m.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if method == "PUT" {
						if m.state.meta("p").Protected != wantProtected {
							t.Fatal("new identity protection was not established before mutation")
						}
						runner.info.RunAs = &runas.Summary{Mode: "user", Username: "worker", HasPassword: true}
					}
					send(w, 200, map[string]any{"ok": true, "persisted": true, "process": map[string]any{"id": runner.info.ID, "run_as": runner.info.RunAs}})
				})
				var w *httptest.ResponseRecorder
				if method == "PUT" {
					w = delegationEdit(m, p, body)
				} else {
					b, _ := json.Marshal(body)
					r := httptest.NewRequest("POST", "http://localhost/processes", bytes.NewReader(b))
					r.RemoteAddr = "127.0.0.1:1234"
					r.Header.Set("Content-Type", "application/json")
					w = httptest.NewRecorder()
					m.createProcess(w, r, p)
				}
				if w.Code != 200 || m.state.meta(runner.info.ID).Protected != wantProtected {
					t.Fatalf("status=%d protection=%t want=%t: %s", w.Code, m.state.meta(runner.info.ID).Protected, wantProtected, w.Body.String())
				}
				if evaluate(&m.state, m.state.user("developer"), runner.info.ID, true).Edit == wantProtected {
					t.Fatal("explicit protection choice did not control delegated editing")
				}
			})
		}
	}
}
