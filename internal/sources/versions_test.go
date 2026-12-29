package sources

import (
	"reflect"
	"strings"
	"testing"
)

func spec(t *testing.T, text string) Spec {
	t.Helper()
	s, err := ParseSpec(text)
	if err != nil {
		t.Fatalf("ParseSpec(%q) gave the error %v", text, err)
	}
	return s
}

func TestSpecAllowsAPrefixAndNotALongerNumber(t *testing.T) {
	for _, c := range []struct {
		spec, version string
		allows        bool
	}{
		{"1.7", "1.7.12", true},
		{"1.7", "1.7", true},
		{"1.7", "1.70.0", false},
		{"1.7", "1.8.0", false},
		{"1", "1.70.0", true},
		{"1", "10.0.0", false},
		{"latest", "0.0.1", true},
		{"1.7.12", "1.7.12", true},
		{"1.7.12", "1.7.120", false},
		{"1.7.12", "1.7.12.1", false},
		{"2.0.0-rc.1", "2.0.0-rc.1.1", false},
	} {
		if got := spec(t, c.spec).Allows(c.version); got != c.allows {
			t.Errorf("%s allows %s = %v; want %v", c.spec, c.version, got, c.allows)
		}
	}
	for text, exact := range map[string]bool{"1.7.12": true, "1.7": false, "26": false, "latest": false, "2.0.0-rc.1": true, "1.8a": true} {
		if got := spec(t, text).Exact(); got != exact {
			t.Errorf("%s is exact = %v; want %v", text, got, exact)
		}
	}
}

func TestParseSpecTakesAVersionAPrefixOrLatestAndNothingElse(t *testing.T) {
	for _, text := range []string{"^1.7", "~1", ">=1.2", "1.x", "*", "1..2", "1.", "", "v1.7", "1.7 || 2"} {
		if _, err := ParseSpec(text); err == nil || !strings.Contains(err.Error(), "an exact version, as 1.7.12, a prefix, as 1.7, or latest") {
			t.Errorf("ParseSpec(%q) gave %v; want it refused, with the forms kit takes", text, err)
		}
	}
}

func TestNewestSkipsPreReleasesForALoosePin(t *testing.T) {
	versions := []string{"1.7.9", "1.8.0-rc.1", "1.7.12", "1.7.10", "1.8.0b2", "1.70.0"}
	for text, want := range map[string]string{"1.7": "1.7.12", "1": "1.70.0", "latest": "1.70.0", "1.8": ""} {
		got, ok := Newest(spec(t, text), versions)
		if got != want || ok != (want != "") {
			t.Errorf("Newest(%s) = %q, %v; want %q", text, got, ok, want)
		}
	}
}

func TestNewestTakesABuildAndADateForReleases(t *testing.T) {
	// A build's metadata (+…) and a date's dashes are no pre-release: only letters after a part's number are.
	for _, version := range []string{"1.0.0+build.5", "2024-01-15", "1.8.0-1"} {
		if got, ok := Newest(spec(t, "latest"), []string{version}); !ok || got != version {
			t.Errorf("Newest(latest, %s) = %q, %v; want it, a release", version, got, ok)
		}
	}
}

func TestNewestTakesAPreReleaseAnExactPinNames(t *testing.T) {
	if got, ok := Newest(spec(t, "1.8.0-rc.1"), []string{"1.7.12", "1.8.0-rc.1"}); got != "1.8.0-rc.1" || !ok {
		t.Errorf("Newest(1.8.0-rc.1) = %q, %v; want the pre-release it names", got, ok)
	}
}

func TestBumpedKeepsThePrecision(t *testing.T) {
	for text, want := range map[string]string{"1.7": "1.8", "1": "1", "1.7.10": "1.8.3", "latest": "latest", "0": "1"} {
		newest := "1.8.3"
		if text == "1" {
			newest = "1.9.0"
		}
		if got := Bumped(spec(t, text), newest); got.Text != want {
			t.Errorf("Bumped(%s, %s) = %s; want %s", text, newest, got.Text, want)
		}
	}
	// An exact pin moves to the newest whole, however many parts it has.
	for text, newest := range map[string]string{"1.7.10": "2.0", "3.8.2": "3.8.2.1", "2.0b1": "2.1"} {
		if got := Bumped(spec(t, text), newest); got.Text != newest {
			t.Errorf("Bumped(%s, %s) = %s; want the newest whole", text, newest, got.Text)
		}
	}
}

func TestVersionsCompareByTheNumbersOfEachPart(t *testing.T) {
	for _, c := range []struct {
		a, b string
		sign int
	}{{"1.0", "1.0-rc", 1}, {"1.0-rc", "1.0", -1}, {"1.0-rc", "1.0-beta", 1}, {"1.2", "1.10", -1}, {"1.0", "1.0", 0},
		{"2.0.0-rc10", "2.0.0-rc9", 1}, {"2.0b10", "2.0b9", 1}, {"2.0b9", "2.0b10", -1}, {"1.0-rc1", "1.0-rc", 1}} {
		if got := compareVersions(c.a, c.b); (got > 0) != (c.sign > 0) || (got < 0) != (c.sign < 0) {
			t.Errorf("compareVersions(%s, %s) = %d; want the sign of %d", c.a, c.b, got, c.sign)
		}
	}
	got := sortedVersions([]string{"1.10.0", "1.9.0", "1.10.0-rc.1", "1.10", "2.0.0", "1.9.10"})
	if want := []string{"2.0.0", "1.10.0", "1.10.0-rc.1", "1.10", "1.9.10", "1.9.0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sortedVersions = %v; want %v", got, want)
	}
}
