package notices

import (
	"strings"
	"testing"

	"spawnpoint/internal/notices/format"
)

func TestEntries(t *testing.T) {
	entries, err := Entries()
	if err != nil {
		t.Fatal(err)
	}
	if format.Render(entries) != Text() {
		t.Error("the entries do not reproduce the complete text")
	}
	byName := map[string]Entry{}
	for _, e := range entries {
		if _, dup := byName[e.Name]; dup {
			t.Errorf("%s is listed twice", e.Name)
		}
		byName[e.Name] = e
		if e.License == "" {
			t.Errorf("%s has no license type", e.Name)
		}
		for _, f := range e.Files {
			if strings.TrimSpace(f.Text) == "" {
				t.Errorf("%s: %s is empty", e.Name, f.Name)
			}
		}
	}
	for _, want := range []struct {
		name     string
		module   bool
		minFiles int
	}{
		{"github.com/dustin/go-humanize", true, 1},
		{"github.com/google/uuid", true, 1},
		{"github.com/mattn/go-isatty", true, 1},
		{"github.com/ncruces/go-strftime", true, 1},
		{"github.com/remyoudompheng/bigfft", true, 1},
		{"golang.org/x/sys", true, 1},
		{"modernc.org/libc", true, 2},
		{"modernc.org/mathutil", true, 1},
		{"modernc.org/memory", true, 2},
		{"modernc.org/sqlite", true, 1},
		{"Go", false, 1},
		{"Lucide", false, 1},
	} {
		e, ok := byName[want.name]
		if !ok {
			t.Errorf("%s is missing", want.name)
			continue
		}
		if len(e.Files) < want.minFiles {
			t.Errorf("%s has %d notice files, want at least %d", want.name, len(e.Files), want.minFiles)
		}
		if want.module && e.Version == "" {
			t.Errorf("%s has no version", want.name)
		}
	}
}
