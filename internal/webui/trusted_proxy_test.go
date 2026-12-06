package webui

import (
	"os/exec"
	"testing"
)

func TestTrustedProxyUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for trusted-proxy UI regression tests")
	}
	output, err := exec.Command(node, "--test", "trusted_proxy_test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("trusted-proxy UI regression tests: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
