package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spawnpoint/internal/notices/format"
)

func collectForTest(t *testing.T) (root string, entries []format.Entry) {
	t.Helper()
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	entries, err = collect(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, entries
}

func TestNoticesUpToDate(t *testing.T) {
	root, entries := collectForTest(t)
	if err := check(filepath.Join(root, filepath.FromSlash(noticesPath)), entries); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFailsWhenEntryRemoved(t *testing.T) {
	_, entries := collectForTest(t)
	file := filepath.Join(t.TempDir(), "notices.txt")
	write := func(entries []format.Entry) {
		t.Helper()
		if err := os.WriteFile(file, []byte(format.Render(entries)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(entries)
	if err := check(file, entries); err != nil {
		t.Fatalf("complete notices were rejected: %v", err)
	}
	for i, e := range entries {
		write(slices.Delete(slices.Clone(entries), i, i+1))
		err := check(file, entries)
		if err == nil {
			t.Errorf("notices without %s were accepted", e.Name)
		} else if !strings.Contains(err.Error(), e.Name+": missing") {
			t.Errorf("the error does not name %s: %v", e.Name, err)
		}
	}
}
