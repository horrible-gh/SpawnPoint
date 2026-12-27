//go:build crossbuild

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBuiltBinaryNotices(t *testing.T) {
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(noticesPath)))
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 {
		t.Fatal("the notices are empty")
	}
	for _, target := range targets {
		t.Run(target.goos+"-"+target.goarch, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "spawnpoint")
			if target.goos == "windows" {
				exe += ".exe"
			}
			if _, err := goCommand(root, target.env(), "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", exe, mainPackage); err != nil {
				t.Fatal(err)
			}
			if target.goos == runtime.GOOS && target.goarch == runtime.GOARCH {
				cmd := exec.Command(exe, "licenses")
				cmd.Dir = dir
				got, err := cmd.Output()
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("licenses printed %d bytes that differ from the %d bytes of notices", len(got), len(want))
				}
				return
			}
			binary, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(binary, want) {
				t.Fatal("the executable does not contain the complete notices")
			}
		})
	}
}
