package webui

import (
	"os/exec"
	"testing"
)

func TestRunAsDelegationUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for UI permission regression tests")
	}
	output, err := exec.Command(node, "--test", "runas_delegation_test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("run-as delegation UI regression tests: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
