// Package geopulse holds the application's version, read from the VERSION
// file at the repository root so there is one place to change it.
package geopulse

import (
	_ "embed"
	"os"
	"runtime/debug"
	"strings"
	"time"
)

//go:embed VERSION
var versionFile string

// Commit and Modified can be set at link time where Go can't read git itself:
// `go run` doesn't stamp VCS details and Docker builds have no .git, so
// scripts/dev.ps1, the Makefile and the Dockerfiles pass
// -X geopulse.Commit=<short sha> (and -X geopulse.Modified=true for a
// working tree with uncommitted changes). A plain `go build` in the
// repository needs neither.
//
// Built is when the binary was built, in UTC (RFC 3339, e.g.
// 2026-12-18T08:30:00Z), passed the same way as -X geopulse.Built=<time>.
// Without it, the executable's file time is used.
var (
	Commit   = ""
	Modified = ""
	Built    = ""
)

// Build describes the running binary.
type Build struct {
	Version  string    `json:"version"`            // semantic version, e.g. "1.0.0"
	Commit   string    `json:"commit,omitempty"`   // short git commit
	Modified bool      `json:"modified,omitempty"` // built from uncommitted changes
	Built    time.Time `json:"built,omitzero"`     // when the binary was built
}

// BuiltAt is the build date and time in local time, e.g. "2026-12-18 08:30",
// or "" when unknown.
func (b Build) BuiltAt() string {
	if b.Built.IsZero() {
		return ""
	}
	return b.Built.Local().Format("2006-01-02 15:04")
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
	b.Built = builtTime()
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

// builtTime is the link-time Built value, else the executable's modification
// time (go run and go build write a fresh binary), else zero.
func builtTime() time.Time {
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(Built)); err == nil {
		return t.UTC()
	}
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			return fi.ModTime().UTC().Truncate(time.Second)
		}
	}
	return time.Time{}
}
