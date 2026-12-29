package client

import (
	"regexp"
	"strings"
)

// SemVer numbers have no fixed width. Comparing digit counts first avoids overflow.
func number(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}

var release = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func numeric(s string) bool { return strings.Trim(s, "0123456789") == "" }

func parseVersion(s string) []string {
	v := release.FindStringSubmatch(s)
	if v == nil {
		return nil
	}
	for id := range strings.SplitSeq(v[4], ".") {
		if len(id) > 1 && id[0] == '0' && numeric(id) {
			return nil
		}
	}
	return v
}

func versions(running, want string) (int, bool) {
	a, b := parseVersion(running), parseVersion(want)
	if a == nil || b == nil || a[1] != b[1] {
		return 0, false
	}
	for _, i := range []int{2, 3} {
		if cmp := number(a[i], b[i]); cmp != 0 {
			return cmp, true
		}
	}
	return prerelease(a[4], b[4]), true
}

func prerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	for a != "" && b != "" {
		x, restA, _ := strings.Cut(a, ".")
		y, restB, _ := strings.Cut(b, ".")
		a, b = restA, restB
		if x == y {
			continue
		}
		switch {
		case numeric(x) && numeric(y):
			return number(x, y)
		case numeric(x):
			return -1
		case numeric(y):
			return 1
		default:
			return strings.Compare(x, y)
		}
	}
	return strings.Compare(a, b)
}
