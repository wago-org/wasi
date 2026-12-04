// Package wasiiface recognizes WASI's versioned Component Model names.
package wasiiface

import "strings"

// Matches accepts a canonical interface name such as wasi:cli/run@0.3
// and older binaries that include the patch version in the name.
func Matches(name, canonical string) bool {
	suffix, ok := strings.CutPrefix(name, canonical)
	return ok && (suffix == "" || strings.HasPrefix(suffix, "."))
}

// InSeries reports whether a versioned interface uses the given WASI series.
func InSeries(name, series string) bool {
	_, version, ok := strings.Cut(name, "@")
	return ok && (version == series || strings.HasPrefix(version, series+"."))
}
