package access

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"spawnpoint/internal/notices"
)

func TestLicensesRoute(t *testing.T) {
	m, _, _ := sessionFixture(t)
	issue := func(id string) (Principal, *http.Cookie) {
		t.Helper()
		w := httptest.NewRecorder()
		p, err := m.issueSession(w, sessionRequest("POST", "/auth/login", nil, "", nil), *m.state.user(id), false)
		if err != nil {
			t.Fatal(err)
		}
		return p, w.Result().Cookies()[0]
	}
	viewer, cookie := issue("viewer")
	if m.state.user("viewer").Role == "admin" {
		t.Fatal("the fixture user must not be an administrator")
	}

	t.Run("signed out", func(t *testing.T) {
		for _, guest := range []bool{false, true} {
			m.mu.Lock()
			m.state.Settings.Guest = guest
			m.mu.Unlock()
			for _, path := range []string{"/licenses", "/licenses?download=1"} {
				if w := sessionCall(m, "GET", path, nil, "", nil); w.Code != 401 {
					t.Errorf("guest access %v: GET %s = %d, want 401", guest, path, w.Code)
				}
			}
		}
	})

	t.Run("entries", func(t *testing.T) {
		w := sessionCall(m, "GET", "/licenses", cookie, "", nil)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var got struct {
			Entries []struct {
				Name, Version, License string
				Files                  []struct{ Name, Text string }
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		want, err := notices.Entries()
		if err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 || len(got.Entries) != len(want) {
			t.Fatalf("%d entries, want %d", len(got.Entries), len(want))
		}
		for i, e := range want {
			g := got.Entries[i]
			if g.Name != e.Name || g.Version != e.Version || g.License != e.License || len(g.Files) != len(e.Files) {
				t.Errorf("entry %d does not match %s", i, e.Name)
				continue
			}
			for j, f := range e.Files {
				if g.Files[j].Name != f.Name || g.Files[j].Text != f.Text {
					t.Errorf("%s: %s does not match", e.Name, f.Name)
				}
			}
		}
	})

	t.Run("download", func(t *testing.T) {
		w := sessionCall(m, "GET", "/licenses?download=1", cookie, "", nil)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="THIRD_PARTY_NOTICES.txt"` {
			t.Errorf("Content-Disposition = %q", got)
		}
		if w.Body.String() != notices.Text() {
			t.Error("the download is not the complete text")
		}
	})

	t.Run("methods", func(t *testing.T) {
		if w := sessionCall(m, "HEAD", "/licenses", cookie, "", nil); w.Code != 200 {
			t.Errorf("HEAD = %d, want 200", w.Code)
		}
		for _, csrf := range []string{"", viewer.CSRF} {
			for _, method := range []string{"POST", "PUT", "DELETE"} {
				if w := sessionCall(m, method, "/licenses", cookie, csrf, nil); w.Code != 405 {
					t.Errorf("%s = %d, want 405", method, w.Code)
				}
			}
		}
	})
}
