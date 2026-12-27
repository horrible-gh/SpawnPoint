// Package notices carries the copyright and license notices of the third-party
// components in the executable.
//
// THIRD_PARTY_NOTICES.txt is generated. Run `go run ./tools/notices` after
// changing a dependency.
package notices

import (
	_ "embed"

	"spawnpoint/internal/notices/format"
)

//go:embed THIRD_PARTY_NOTICES.txt
var text string

type (
	// Entry is one third-party component and its notices.
	Entry = format.Entry
	// File is one notice file of an Entry.
	File = format.File
)

// Text returns the complete notices.
func Text() string { return text }

// Entries returns the notices by component, in the order of Text.
func Entries() ([]Entry, error) { return format.Parse(text) }
