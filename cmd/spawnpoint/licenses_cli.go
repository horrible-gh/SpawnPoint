package main

import (
	"fmt"
	"io"
	"os"

	"spawnpoint/internal/notices"
)

// licensesCommand prints the third-party notices. It needs no server,
// database, configuration or administrator rights.
func licensesCommand(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "licenses" {
		return 0, false
	}
	return runLicensesCommand(args[1:], os.Stdout, os.Stderr), true
}

func runLicensesCommand(args []string, out, errOut io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(errOut, "사용법: spawnpoint licenses")
		return 1
	}
	if _, err := io.WriteString(out, notices.Text()); err != nil {
		fmt.Fprintln(errOut, "SpawnPoint:", err)
		return 1
	}
	return 0
}
