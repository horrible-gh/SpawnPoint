//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLocalProxyKeyMustBeProtectedRegularFile(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "service.db.local-admin-key")
	if err := os.WriteFile(regular, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := openLocalSetupToken(regular)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Chmod(regular, 0644); err != nil {
		t.Fatal(err)
	}
	if f, err = openLocalSetupToken(regular); err == nil {
		f.Close()
		t.Fatal("accepted readable-by-others local key")
	}
	if err := os.Chmod(regular, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.local-admin-key")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	if f, err = openLocalSetupToken(link); err == nil {
		f.Close()
		t.Fatal("followed local key symlink")
	}
	fifo := filepath.Join(dir, "fifo.local-admin-key")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if f, err = openLocalSetupToken(fifo); err == nil {
		f.Close()
		t.Fatal("accepted FIFO as local key")
	}
}
