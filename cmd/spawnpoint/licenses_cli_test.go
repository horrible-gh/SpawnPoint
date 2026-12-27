package main

import (
	"bytes"
	"strings"
	"testing"

	"spawnpoint/internal/notices"
)

func TestLicensesCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"proxy"}, {"--licenses"}} {
		if _, handled := licensesCommand(args); handled {
			t.Errorf("handled %q", args)
		}
	}

	var out, errOut bytes.Buffer
	if code := runLicensesCommand(nil, &out, &errOut); code != 0 {
		t.Fatalf("exit code %d: %s", code, errOut.String())
	}
	if out.Len() == 0 || out.String() != notices.Text() {
		t.Errorf("printed %d bytes that are not the complete notices", out.Len())
	}
	if errOut.Len() != 0 {
		t.Errorf("unexpected error output: %s", errOut.String())
	}

	out.Reset()
	if code := runLicensesCommand([]string{"extra"}, &out, &errOut); code == 0 {
		t.Error("accepted an extra argument")
	}
	if out.Len() != 0 {
		t.Errorf("printed %d bytes for an invalid command", out.Len())
	}
	if !strings.Contains(errOut.String(), "spawnpoint licenses") {
		t.Errorf("did not print the usage: %q", errOut.String())
	}
}
