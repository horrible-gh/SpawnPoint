// Command notices generates internal/notices/THIRD_PARTY_NOTICES.txt.
//
//	go run ./tools/notices         write the file
//	go run ./tools/notices -check  fail when the file is out of date
//
// The modules are the ones linked into the released executables, not the ones
// listed in go.mod: each target links a different set.
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"spawnpoint/internal/notices/format"
)

const (
	mainPackage = "./cmd/spawnpoint"
	noticesPath = "internal/notices/THIRD_PARTY_NOTICES.txt"
)

type target struct{ goos, goarch string }

// targets are the platforms SpawnPoint is released for.
var targets = []target{
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"windows", "amd64"},
}

// env is the environment for running the go command for a target. GOFLAGS and
// GOWORK are cleared so that local settings do not change the result.
func (t target) env() []string {
	return append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t.goos, "GOARCH="+t.goarch, "GOFLAGS=", "GOWORK=off")
}

// fixed holds the notices of components that are not Go modules.
//
//go:embed fixed
var fixed embed.FS

// fixedEntries maps a component name to its directory in fixed. No version is
// recorded: the Go patch release depends on the machine, and the icons were
// copied into the page without one.
var fixedEntries = []struct{ name, dir string }{
	{"Go", "fixed/go"},
	{"Lucide", "fixed/lucide"},
}

func main() {
	checkOnly := flag.Bool("check", false, "fail when the committed file is out of date")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*checkOnly); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(checkOnly bool) error {
	root, err := moduleRoot()
	if err != nil {
		return err
	}
	file := filepath.Join(root, filepath.FromSlash(noticesPath))
	if !checkOnly {
		// The file is embedded in the package being listed, and the go
		// command refuses to list it while the file is missing.
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			if err := os.WriteFile(file, nil, 0o644); err != nil {
				return err
			}
		}
	}
	entries, err := collect(root)
	if err != nil {
		return err
	}
	if checkOnly {
		return check(file, entries)
	}
	return os.WriteFile(file, []byte(format.Render(entries)), 0o644)
}

func moduleRoot() (string, error) {
	out, err := goCommand("", nil, "env", "GOMOD")
	if err != nil {
		return "", err
	}
	mod := strings.TrimSpace(string(out))
	if filepath.Base(mod) != "go.mod" {
		return "", errors.New("run this inside the SpawnPoint repository")
	}
	return filepath.Dir(mod), nil
}

func goCommand(dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir, cmd.Env = dir, env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, stderr.Bytes())
	}
	return out, nil
}

// module is a linked module and the directories searched for its notices.
type module struct {
	version string
	root    string
	dirs    map[string]bool // Slash-separated, relative to root.
}

// collect returns every entry sorted by name.
func collect(root string) ([]format.Entry, error) {
	modules, err := linkedModules(root)
	if err != nil {
		return nil, err
	}
	var entries []format.Entry
	for name, m := range modules {
		dirs := make([]string, 0, len(m.dirs))
		for dir := range m.dirs {
			dirs = append(dirs, dir)
		}
		e, err := newEntry(name, m.version, os.DirFS(m.root), dirs)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	for _, f := range fixedEntries {
		sub, err := fs.Sub(fixed, f.dir)
		if err != nil {
			return nil, err
		}
		e, err := newEntry(f.name, "", sub, []string{"."})
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b format.Entry) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return entries, nil
}

// linkedModules merges the modules linked into the executable of each target.
func linkedModules(root string) (map[string]*module, error) {
	outputs := make([][]byte, len(targets))
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Go(func() {
			outputs[i], errs[i] = goCommand(root, t.env(), "list", "-deps", "-json=Dir,Module", mainPackage)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	modules := map[string]*module{}
	for _, out := range outputs {
		for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
			var pkg struct {
				Dir    string
				Module *struct {
					Path, Version, Dir string
					Main               bool
				}
			}
			if err := dec.Decode(&pkg); err != nil {
				return nil, err
			}
			if pkg.Module == nil || pkg.Module.Main {
				continue
			}
			m := modules[pkg.Module.Path]
			if m == nil {
				m = &module{version: pkg.Module.Version, root: pkg.Module.Dir, dirs: map[string]bool{}}
				modules[pkg.Module.Path] = m
			}
			rel, err := filepath.Rel(m.root, pkg.Dir)
			if err != nil {
				return nil, err
			}
			for dir := filepath.ToSlash(rel); ; dir = path.Dir(dir) {
				m.dirs[dir] = true
				if dir == "." {
					break
				}
			}
		}
	}
	return modules, nil
}

var noticePrefixes = []string{"LICENSE", "LICENCE", "COPYING", "COPYRIGHT", "NOTICE", "PATENTS"}

func isNotice(name string) bool {
	name = strings.ToUpper(name)
	return slices.ContainsFunc(noticePrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

// newEntry reads every notice file in dirs. A component without one, or whose
// license is not recognized, is an error: both need a person to look at it.
func newEntry(name, version string, fsys fs.FS, dirs []string) (format.Entry, error) {
	e := format.Entry{Name: name, Version: version}
	for _, dir := range dirs {
		items, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return e, fmt.Errorf("%s: %w", name, err)
		}
		for _, item := range items {
			if item.IsDir() || !isNotice(item.Name()) {
				continue
			}
			file := path.Join(dir, item.Name())
			text, err := fs.ReadFile(fsys, file)
			if err != nil {
				return e, fmt.Errorf("%s: %w", name, err)
			}
			e.Files = append(e.Files, format.File{Name: file, Text: toLF(string(text))})
		}
	}
	if len(e.Files) == 0 {
		return e, fmt.Errorf("%s %s has no notice file", name, version)
	}
	slices.SortFunc(e.Files, func(a, b format.File) int { return strings.Compare(a.Name, b.Name) })
	if e.License = licenseTypes(e.Files); e.License == "" {
		return e, fmt.Errorf("%s %s has a license that licenseTypes does not recognize", name, version)
	}
	return e, nil
}

func toLF(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// licenseTypes names the licenses whose text appears in the files.
func licenseTypes(files []format.File) string {
	found := map[string]bool{}
	for _, f := range files {
		text := strings.ToLower(strings.Join(strings.Fields(f.Text), " "))
		has := func(s string) bool { return strings.Contains(text, s) }
		if has("permission is hereby granted, free of charge, to any person obtaining a copy") {
			found["MIT"] = true
		}
		if has("permission to use, copy, modify, and/or distribute this software for any purpose with or without fee") {
			found["ISC"] = true
		}
		if has("redistribution and use in source and binary forms") {
			if has("neither the name") {
				found["BSD-3-Clause"] = true
			} else {
				found["BSD-2-Clause"] = true
			}
		}
		if has("apache license version 2.0") {
			found["Apache-2.0"] = true
		}
		if has("mozilla public license version 2.0") || has("mozilla public license, version 2.0") {
			found["MPL-2.0"] = true
		}
	}
	names := make([]string, 0, len(found))
	for name := range found {
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, " AND ")
}

// check compares a notices file with the entries it should contain and
// describes every difference.
func check(file string, want []format.Entry) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if string(data) == format.Render(want) {
		return nil
	}
	var reasons []string
	if got, err := format.Parse(string(data)); err != nil {
		reasons = []string{err.Error()}
	} else {
		reasons = differences(got, want)
	}
	return fmt.Errorf("%s is out of date:\n  %s\nRun `go run ./tools/notices` and commit the result",
		filepath.Base(file), strings.Join(reasons, "\n  "))
}

func differences(got, want []format.Entry) []string {
	var reasons []string
	find := func(entries []format.Entry, name string) *format.Entry {
		i := slices.IndexFunc(entries, func(e format.Entry) bool { return e.Name == name })
		if i < 0 {
			return nil
		}
		return &entries[i]
	}
	for _, w := range want {
		g := find(got, w.Name)
		switch {
		case g == nil:
			reasons = append(reasons, w.Name+": missing")
		case g.Version != w.Version:
			reasons = append(reasons, fmt.Sprintf("%s: version is %q, want %q", w.Name, g.Version, w.Version))
		case g.License != w.License:
			reasons = append(reasons, fmt.Sprintf("%s: license is %q, want %q", w.Name, g.License, w.License))
		case !slices.Equal(g.Files, w.Files):
			reasons = append(reasons, w.Name+": notice files differ")
		}
	}
	for _, g := range got {
		if find(want, g.Name) == nil {
			reasons = append(reasons, g.Name+": not part of the executable")
		}
	}
	if len(reasons) == 0 {
		reasons = []string{"entries are repeated or in a different order"}
	}
	return reasons
}
