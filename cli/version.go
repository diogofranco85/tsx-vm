package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Set by ./tsv.sh build-toolchain through -ldflags -X; a plain `go build` or
// `go run` leaves them empty and versionLine falls back to the VCS stamp Go
// records in the binary.
var (
	version   string
	buildDate string
)

// versionLine is what `tsv --version` prints, e.g.
// tsv 0.1.0 (commit 9481395, built 2026-12-14T13:40:00Z, go1.22.5 linux/amd64)
func versionLine() string {
	v, date, commit, dirty := version, buildDate, "unknown", false
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				commit = s.Value[:min(7, len(s.Value))]
			case "vcs.modified":
				dirty = s.Value == "true"
			case "vcs.time":
				if date == "" {
					date = s.Value + " (commit time)"
				}
			}
		}
	}
	if v == "" {
		v = "dev"
	}
	if date == "" {
		date = "unknown"
	}
	if dirty {
		commit += "-dirty"
	}
	return fmt.Sprintf("tsv %s (commit %s, built %s, %s %s/%s)", v, commit, date, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}
