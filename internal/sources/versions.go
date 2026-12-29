package sources

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Spec is the versions a pin allows, as kit.yml writes them: an exact version (1.7.12), a prefix (1.7, 1), or latest.
type Spec struct{ Text string }

// specShape is a version, or a prefix of one: parts of digits, letters, and - + _, between dots, the first of which
// starts with a digit.
var specShape = regexp.MustCompile(`^[0-9][0-9A-Za-z+_-]*(\.[0-9A-Za-z+_-]+)*$`)

// ParseSpec reads the versions a pin allows. It takes an exact version, a prefix, or latest, and nothing else: no
// range, as ^1.7, and no wildcard, as 1.x.
func ParseSpec(text string) (Spec, error) {
	parts := strings.Split(text, ".")
	if text != "latest" && (!specShape.MatchString(text) || slices.ContainsFunc(parts, func(p string) bool { return p == "x" || p == "X" })) {
		return Spec{}, fmt.Errorf("%q is no version kit takes: a pin's version is an exact version, as 1.7.12, a prefix, "+
			"as 1.7, or latest", text)
	}
	return Spec{text}, nil
}

// Allows says whether the spec allows a version: latest allows every version, an exact version itself alone, and a
// prefix itself and every version that starts with it and a dot, so 1.7 allows 1.7.12 and never 1.70.0.
func (s Spec) Allows(version string) bool {
	return s.Text == "latest" || version == s.Text || (!s.Exact() && strings.HasPrefix(version, s.Text+"."))
}

// Exact says whether the spec names one version: three parts or more, or a part that is not a number alone, as a
// pre-release's.
func (s Spec) Exact() bool {
	return s.Text != "latest" && (strings.Count(s.Text, ".") >= 2 || prerelease(s.Text))
}

// Newest gives the newest version the spec allows, comparing each part by its number, and never a pre-release unless
// the spec is exact, and so names it.
func Newest(s Spec, versions []string) (string, bool) {
	for _, v := range sortedVersions(versions) {
		if s.Allows(v) && (s.Exact() || !prerelease(v)) {
			return v, true
		}
	}
	return "", false
}

// Bumped gives the spec at a newer release, as precise as it was: 1.7 becomes 1.8 at 1.8.3, an exact version the
// newest whole, and latest stays latest.
func Bumped(s Spec, newest string) Spec {
	switch {
	case s.Text == "latest":
		return s
	case s.Exact():
		return Spec{newest}
	}
	parts := strings.Split(newest, ".")
	if n := strings.Count(s.Text, ".") + 1; n < len(parts) {
		parts = parts[:n]
	}
	return Spec{strings.Join(parts, ".")}
}

// part is one part of a version, between dots: its number, and what follows it, as -rc in 0-rc.
type part struct {
	number int
	rest   string
}

func partsOf(version string) []part {
	var parts []part
	for _, text := range strings.Split(version, ".") {
		digits := len(text) - len(strings.TrimLeft(text, "0123456789"))
		n, _ := strconv.Atoi(text[:digits])
		parts = append(parts, part{n, text[digits:]})
	}
	return parts
}

// prerelease says whether a version is a pre-release: a letter follows the number of one of its parts, as in
// 1.8.0-rc.1 and 2.0b1. A build's metadata, after a +, is none of it, and a date's dashes are no letters.
func prerelease(version string) bool {
	version, _, _ = strings.Cut(version, "+")
	return slices.ContainsFunc(partsOf(version), func(p part) bool {
		return strings.ContainsFunc(p.rest, func(r rune) bool { return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' })
	})
}

// compareVersions orders two versions part by part: by each part's number, then by what follows it, where a part
// with nothing after its number is the release, and newer than any pre-release of it. A version with more parts is
// newer than its prefix.
func compareVersions(a, b string) int {
	pa, pb := partsOf(a), partsOf(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, y := pa[i], pb[i]
		switch {
		case x.number != y.number:
			return x.number - y.number
		case x.rest == y.rest:
		case x.rest == "":
			return 1
		case y.rest == "":
			return -1
		default:
			return compareRests(x.rest, y.rest)
		}
	}
	return len(pa) - len(pb)
}

// compareRests orders what follows two parts' numbers, as rc9 and rc10: run by run, a run of digits by its number,
// and the rest as text.
func compareRests(a, b string) int {
	for a != "" && b != "" {
		ra, rb := run(a), run(b)
		na, errA := strconv.Atoi(ra)
		nb, errB := strconv.Atoi(rb)
		switch {
		case errA == nil && errB == nil && na != nb:
			return na - nb
		case (errA != nil || errB != nil) && ra != rb:
			return strings.Compare(ra, rb)
		}
		a, b = a[len(ra):], b[len(rb):]
	}
	return len(a) - len(b)
}

// run gives the first run of a text: its digits, or what is not a digit.
func run(text string) string {
	digit := '0' <= text[0] && text[0] <= '9'
	n := strings.IndexFunc(text, func(r rune) bool { return ('0' <= r && r <= '9') != digit })
	if n < 0 {
		return text
	}
	return text[:n]
}

// sortedVersions gives versions newest first.
func sortedVersions(versions []string) []string {
	sorted := slices.Clone(versions)
	slices.SortStableFunc(sorted, func(a, b string) int { return compareVersions(b, a) })
	return sorted
}
