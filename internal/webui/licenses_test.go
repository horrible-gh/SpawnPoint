package webui

import (
	"os/exec"
	"testing"
)

func TestLicensesUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for licenses UI regression tests")
	}
	output, err := exec.Command(node, "--test", "licenses_test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("licenses UI regression tests: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
