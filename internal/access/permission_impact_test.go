package access

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"spawnpoint/internal/runas"
	"spawnpoint/internal/runner"
)

func TestGroupMovePreviewIncludesProtectionChangeWithoutSaving(t *testing.T) {
	m, _ := bootstrapFixture(t)
	state := fixturePolicy()
	state.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 2}
	state.ProcessGroups = append(state.ProcessGroups, ProcessGroup{ID: "destination", Name: "Target", Rules: map[string]Grant{"g:dev": {Level: 3}}})
	meta := state.meta("p")
	meta.Protected = true
	state.Processes["p"] = meta
	if err := m.commit(state, "test", "fixture", "p", ""); err != nil {
		t.Fatal(err)
	}
	m.runner = &groupEditRunner{info: runner.Info{ID: "p", Label: "FlowGate", RunAs: &runas.Summary{Mode: "user", Username: "flowgate"}}}
	principal, err := m.issueSession(httptest.NewRecorder(), httptest.NewRequest("GET", "http://localhost/auth/me", nil), *m.state.user("admin"), false)
	if err != nil {
		t.Fatal(err)
	}
	revision := m.revision
	for _, protected := range []bool{true, false} {
		body, _ := json.Marshal(map[string]any{"action": "bulk", "ids": []string{"p"}, "destination": "destination", "protected": protected, "revision": revision})
		r := httptest.NewRequest("POST", "http://localhost/api/access/preview", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.adminAction(w, r, principal, true)
		if w.Code != 200 {
			t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
		}
		var response struct {
			Impact struct {
				Gained  int              `json:"gained"`
				Blocked []map[string]any `json:"blocked"`
			} `json:"impact"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		wantGain, wantBlocked := 2, 0
		if protected {
			wantGain, wantBlocked = 0, 2
		}
		if response.Impact.Gained != wantGain || len(response.Impact.Blocked) != wantBlocked {
			t.Fatalf("preview omitted final protection=%t: %s", protected, w.Body.String())
		}
		if m.state.meta("p").PG != "pg-default" || !m.state.meta("p").Protected || m.revision != revision {
			t.Fatal("preview mutated live policy")
		}
	}
}

func TestImpactExplainsProtectionWithoutInventingPermissionChanges(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		protected, specific, reverse  bool
		wantGained, wantLost, blocked int
	}{
		{"protected_identity", true, true, false, 0, 0, 2},
		{"delegated_identity", false, true, false, 2, 0, 0},
		{"protected_service", true, false, false, 0, 0, 2},
		{"ordinary_service", false, false, false, 2, 0, 0},
		{"protected_grant_reduction", true, true, true, 0, 0, 2},
		{"delegated_grant_reduction", false, true, true, 0, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := fixturePolicy()
			before.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 2}
			meta := before.meta("p")
			meta.Protected = tc.protected
			before.Processes["p"] = meta
			after, err := cloneState(before)
			if err != nil {
				t.Fatal(err)
			}
			after.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 3}
			if tc.reverse {
				before, after = after, before
			}
			info := runner.Info{ID: "p", Label: "FlowGate"}
			if tc.specific {
				info.RunAs = &runas.Summary{Mode: "user", Username: "flowgate"}
			}
			m := &Manager{runner: &groupEditRunner{info: info}}
			got := m.impact(&before, &after)
			blocked := got["blocked"].([]map[string]any)
			if got["gained"] != tc.wantGained || got["lost"] != tc.wantLost || len(blocked) != tc.blocked {
				t.Fatalf("impact=%+v", got)
			}
			for _, row := range blocked {
				if row["reason"] != "편집·삭제 보호" || row["process"] != "FlowGate" || (row["user"] != "reference" && row["user"] != "developer") {
					t.Fatalf("incorrect restriction explanation: %+v", row)
				}
			}
		})
	}
}

func TestImpactProtectionExplanationRespectsExceptionsAndRoleLimits(t *testing.T) {
	before := managerFixture()
	before.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 2}
	meta := before.meta("p")
	meta.Protected = true
	meta.Overrides["u:reference"] = Grant{Level: 2}
	meta.Overrides["u:developer"] = Grant{Level: 2}
	before.Processes["p"] = meta
	after, err := cloneState(before)
	if err != nil {
		t.Fatal(err)
	}
	after.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 3, Remove: true}
	m := &Manager{runner: &groupEditRunner{info: runner.Info{ID: "p", Label: "worker"}}}
	got := m.impact(&before, &after)
	blocked := got["blocked"].([]map[string]any)
	if got["gained"] != 0 || got["lost"] != 0 || len(blocked) != 1 || blocked[0]["user"] != "manager" {
		t.Fatalf("protection explanation ignored direct exceptions or role limits: %+v", got)
	}
}

func TestImpactBoundsProtectionExplanations(t *testing.T) {
	before := defaultState()
	before.Users = []User{{ID: "admin", Role: "admin", Status: "active"}}
	for i := 0; i < 501; i++ {
		id := fmt.Sprintf("user-%d", i)
		before.Users = append(before.Users, User{ID: id, Login: id, Role: "reference", Status: "active", Groups: []string{"dev"}})
	}
	before.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 2}
	before.Processes["p"] = ProcessMeta{PG: "pg-default", Protected: true}
	after, err := cloneState(before)
	if err != nil {
		t.Fatal(err)
	}
	after.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 3}
	m := &Manager{runner: &groupEditRunner{info: runner.Info{ID: "p", Label: "worker"}}}
	got := m.impact(&before, &after)
	if len(got["blocked"].([]map[string]any)) != 500 || got["blocked_truncated"] != true || got["truncated"] != false {
		t.Fatal("protection explanation rows must be capped separately from changed permission rows")
	}
}

func TestSnapshotUsesExplicitProtectionForDelegatedExecutionAccount(t *testing.T) {
	m, _ := bootstrapFixture(t)
	state := fixturePolicy()
	state.ProcessGroups[0].Rules["g:dev"] = Grant{Level: 3}
	if err := m.commit(state, "test", "fixture", "p", ""); err != nil {
		t.Fatal(err)
	}
	m.runner = &groupEditRunner{info: runner.Info{ID: "p", Label: "FlowGate", RunAs: &runas.Summary{Mode: "user", Username: "flowgate"}, Env: map[string]string{"MODE": "test"}}}
	principals := map[string]Principal{}
	for _, role := range []string{"admin", "reference", "developer"} {
		principal, err := m.issueSession(httptest.NewRecorder(), httptest.NewRequest("GET", "http://localhost/auth/me", nil), *m.state.user(role), false)
		if err != nil {
			t.Fatal(err)
		}
		principals[role] = principal
		snapshot, err := m.snapshot(principal)
		if err != nil {
			t.Fatal(err)
		}
		rows := snapshot["db"].(map[string]any)["processes"].([]map[string]any)
		if len(rows) != 1 || rows[0]["protected"] != false || rows[0]["account"] != "flowgate" || !rows[0]["capabilities"].(Capabilities).Edit {
			t.Fatalf("%s snapshot contradicts delegated permission: %+v", role, rows)
		}
		if rows[0]["env"].(map[string]string)["MODE"] != "test" {
			t.Fatal("delegated editor cannot load environment fields for editing")
		}
	}
	meta := m.state.meta("p")
	meta.Protected = true
	m.state.Processes["p"] = meta
	snapshot, err := m.snapshot(principals["reference"])
	if err != nil {
		t.Fatal(err)
	}
	row := snapshot["db"].(map[string]any)["processes"].([]map[string]any)[0]
	if row["protected"] != true || row["capabilities"].(Capabilities).Edit || len(row["env"].(map[string]string)) != 0 {
		t.Fatalf("protection did not update snapshot and environment redaction: %+v", row)
	}
}
