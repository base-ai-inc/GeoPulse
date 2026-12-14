// Package geopulse holds the application's version, read from the VERSION
// file at the repository root so there is one place to change it.
package geopulse

import (
	_ "embed"
	"runtime/debug"
	"strings"
)

//go:embed VERSION
var versionFile string

// Commit and Modified can be set at link time where Go can't read git itself:
// `go run` doesn't stamp VCS details and Docker builds have no .git, so
// scripts/dev.ps1, the Makefile and the Dockerfiles pass
// -X geopulse.Commit=<short sha> (and -X geopulse.Modified=true for a
// working tree with uncommitted changes). A plain `go build` in the
// repository needs neither.
var (
	Commit   = ""
	Modified = ""
)

// Build describes the running binary.
type Build struct {
	Version  string `json:"version"`            // semantic version, e.g. "1.0.0"
	Commit   string `json:"commit,omitempty"`   // short git commit
	Modified bool   `json:"modified,omitempty"` // built from uncommitted changes
}

// Version is the semantic version from the VERSION file.
func Version() string {
	v := strings.TrimSpace(versionFile)
	if v == "" {
		return "dev"
	}
	return v
}

// Info returns the version plus the git commit when it is known.
func Info() Build {
	b := Build{Version: Version(), Commit: Commit, Modified: Modified == "true"}
	if b.Commit == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					b.Commit = s.Value
				case "vcs.modified":
					b.Modified = s.Value == "true"
				}
			}
		}
	}
	if len(b.Commit) > 7 {
		b.Commit = b.Commit[:7]
	}
	return b
}

// String is the version with its build, e.g. "1.0.0 (91438f2)" or
// "1.0.0 (91438f2, modified)"; just "1.0.0" when the commit is unknown.
func (b Build) String() string {
	if b.Commit == "" {
		return b.Version
	}
	if b.Modified {
		return b.Version + " (" + b.Commit + ", modified)"
	}
	return b.Version + " (" + b.Commit + ")"
}
