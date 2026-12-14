// Package version carries the build identity of the portier binary.
package version

import (
	"fmt"
	"strconv"
	"strings"
)

// These values are replaced with -ldflags at release time.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns the bare version, suitable for comparison and display.
func String() string { return Version }

// Full returns the version with commit and build date.
func Full() string { return fmt.Sprintf("%s (%s, %s)", Version, Commit, Date) }

// Compare orders two dotted numeric versions. A missing component counts as
// zero, so "1.2" equals "1.2.0". A value that is not dotted numeric (including
// "dev") compares equal so a development build is never rejected by a floor.
func Compare(a, b string) int {
	as, okA := parse(a)
	bs, okB := parse(b)
	if !okA || !okB {
		return 0
	}
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

// AtLeast reports whether running satisfies the minimum version. A development
// build is always accepted.
func AtLeast(running, minimum string) bool {
	if running == "dev" || minimum == "" {
		return true
	}
	return Compare(running, minimum) >= 0
}

func parse(v string) ([]int, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if v == "" {
		return nil, false
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}
