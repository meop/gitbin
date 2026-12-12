package config

import (
	"strconv"
	"strings"

	"github.com/meop/golie/vers"
)

// Version pins and junk-stripping are golie's. Ordering is gitbin's own, since it meets pre-release tags.

type (
	PinLevel   = vers.PinLevel
	Constraint = vers.Constraint
)

const (
	PinMajor = vers.PinMajor
	PinMinor = vers.PinMinor
	PinExact = vers.PinExact
)

// ParseConstraint parses a version string into a Constraint. Leading junk is stripped, so a full release tag works.
func ParseConstraint(s string) (Constraint, error) { return vers.ParseConstraint(s) }

// CompareVersions returns 1 if a > b, -1 if a < b, 0 if equal, by semver precedence after leading junk is stripped. A
// missing numeric part counts as 0; a word with a trailing number compares by it. Build metadata is ignored.
func CompareVersions(a, b string) int {
	an, ap := versionCore(a)
	bn, bp := versionCore(b)
	for i := range max(len(an), len(bn), 3) {
		ai, bi := 0, 0
		if i < len(an) {
			ai = an[i]
		}
		if i < len(bn) {
			bi = bn[i]
		}
		if ai != bi {
			return cmpInt(ai, bi)
		}
	}
	switch {
	case ap == "" && bp == "":
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	return comparePrerelease(ap, bp)
}

// Matches reports whether tag satisfies the pin: its major, its minor for a minor pin, or the whole version for an
// exact one. tag may carry any leading junk.
func Matches(c Constraint, tag string) bool {
	parts, _ := versionCore(tag)
	if len(parts) == 0 || parts[0] != c.Major {
		return false
	}
	if c.Level >= PinMinor && (len(parts) < 2 || parts[1] != c.Minor) {
		return false
	}
	if c.Level == PinExact {
		return NormalizeVersion(tag) == c.Raw
	}
	return true
}

// IsPrerelease reports whether v carries a pre-release part after its numbers. Build metadata alone is not one.
func IsPrerelease(v string) bool {
	_, pre := versionCore(v)
	return pre != ""
}

func versionCore(v string) ([]int, string) {
	_, ver, trailing, ok := vers.SplitJunk(v)
	if !ok {
		return nil, ""
	}
	parts := make([]int, 0, 4)
	for p := range strings.SplitSeq(ver, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		parts = append(parts, n)
	}
	if i := strings.IndexByte(trailing, '+'); i >= 0 {
		trailing = trailing[:i]
	}
	return parts, strings.TrimLeft(trailing, "-.")
}

func comparePrerelease(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(as), len(bs)) {
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an != bn {
				return cmpInt(an, bn)
			}
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		default:
			if c := compareWord(as[i], bs[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(as), len(bs))
}

func compareWord(a, b string) int {
	al, bl := strings.TrimRight(a, "0123456789"), strings.TrimRight(b, "0123456789")
	if al == bl && al != a && bl != b {
		an, aerr := strconv.Atoi(a[len(al):])
		bn, berr := strconv.Atoi(b[len(bl):])
		if aerr == nil && berr == nil {
			return cmpInt(an, bn)
		}
	}
	return strings.Compare(a, b)
}

func cmpInt(a, b int) int {
	switch {
	case a > b:
		return 1
	case a < b:
		return -1
	}
	return 0
}

// NormalizeVersion strips all leading non-digit characters from a version string.
func NormalizeVersion(v string) string { return vers.Normalize(v) }
