// Package version reports the build identity and compares stable release tags.
package version

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Injected by the build using -ldflags -X.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
}

func Current() Info { return Info{Version: Version, Commit: Commit, Date: Date} }

func String() string {
	if Commit == "unknown" || Commit == "" {
		return Version
	}
	return fmt.Sprintf("%s (%.7s)", Version, Commit)
}

// Parse accepts only the release workflow's vMAJOR.MINOR.PATCH format.
func Parse(tag string) ([3]uint64, error) {
	var version [3]uint64
	raw, prefixed := strings.CutPrefix(tag, "v")
	parts := strings.Split(raw, ".")
	if !prefixed || len(parts) != len(version) {
		return version, fmt.Errorf("invalid release tag %q", tag)
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil || (len(part) > 1 && part[0] == '0') {
			return [3]uint64{}, fmt.Errorf("invalid release tag %q", tag)
		}
		version[i] = n
	}
	return version, nil
}

func Newer(remote, local string) bool {
	next, err := Parse(remote)
	if err != nil {
		return false
	}
	if local == "dev" {
		return true
	}
	current, err := Parse(local)
	return err == nil && slices.Compare(next[:], current[:]) > 0
}
