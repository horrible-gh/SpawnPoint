// Package format defines the layout of THIRD_PARTY_NOTICES.txt.
//
// It is separate from the package that embeds the file so that the generator
// can be compiled when the file does not exist yet.
package format

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Entry is one third-party component and its notices.
type Entry struct {
	Name    string
	Version string // Empty when the component is not tied to a version.
	License string // SPDX expression of the license texts found in Files.
	Files   []File
}

// File is one notice file. Name is relative to the component root.
type File struct {
	Name string
	Text string
}

var (
	entryRule = strings.Repeat("=", 80) + "\n"
	fileRule  = strings.Repeat("-", 80) + "\n"
)

// Render writes the entries in the given order.
//
// Every text is preceded by its length in bytes. License texts contain rules
// and headings of their own, so a separator alone could not be told apart from
// the text around it.
func Render(entries []Entry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(entryRule)
		fmt.Fprintf(&b, "Name: %s\n", e.Name)
		if e.Version != "" {
			fmt.Fprintf(&b, "Version: %s\n", e.Version)
		}
		fmt.Fprintf(&b, "License: %s\n", e.License)
		for _, f := range e.Files {
			b.WriteString(fileRule)
			fmt.Fprintf(&b, "File: %s\nBytes: %d\n\n%s\n", f.Name, len(f.Text), f.Text)
		}
	}
	return b.String()
}

// Parse reads what Render wrote.
func Parse(text string) ([]Entry, error) {
	if text == "" {
		return nil, errors.New("no entries")
	}
	p := parser{rest: text}
	var entries []Entry
	for p.rest != "" && p.err == nil {
		p.expect(entryRule)
		e := Entry{Name: p.field("Name")}
		if strings.HasPrefix(p.rest, "Version: ") {
			e.Version = p.field("Version")
		}
		e.License = p.field("License")
		for p.err == nil && strings.HasPrefix(p.rest, fileRule) {
			p.expect(fileRule)
			e.Files = append(e.Files, p.file())
		}
		if p.err == nil && len(e.Files) == 0 {
			p.err = errors.New("no notice files")
		}
		if p.err != nil {
			return nil, fmt.Errorf("entry %d (%s): %w", len(entries)+1, e.Name, p.err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// parser consumes text from the front and keeps the first error.
type parser struct {
	rest string
	err  error
}

func (p *parser) expect(s string) {
	if p.err != nil {
		return
	}
	rest, ok := strings.CutPrefix(p.rest, s)
	if !ok {
		p.err = fmt.Errorf("expected %q", s)
		return
	}
	p.rest = rest
}

func (p *parser) field(key string) string {
	p.expect(key + ": ")
	if p.err != nil {
		return ""
	}
	value, rest, ok := strings.Cut(p.rest, "\n")
	if !ok || value == "" {
		p.err = fmt.Errorf("%s has no value", key)
		return ""
	}
	p.rest = rest
	return value
}

func (p *parser) file() File {
	f := File{Name: p.field("File")}
	size := p.field("Bytes")
	p.expect("\n")
	if p.err != nil {
		return f
	}
	n, err := strconv.Atoi(size)
	if err != nil || n < 0 || n > len(p.rest) {
		p.err = fmt.Errorf("%s: invalid length %q", f.Name, size)
		return f
	}
	f.Text, p.rest = p.rest[:n], p.rest[n:]
	p.expect("\n")
	return f
}
