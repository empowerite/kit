package toolchain

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/sources"
)

// loose gives a desk whose repository pins kit:shellcheck@0.11, locked at 0.11.0, and whose forge holds 0.11.1 and
// 0.12.0 since, and 0.13.0-rc.1, a pre-release.
func loose(t *testing.T) Desk {
	t.Helper()
	d := desk(t)
	p, l, err := Add(ctx, d, open(t, d), "kit:shellcheck@0.11", false)
	if err != nil || l.Version != "0.11.0" || l.Pin != "kit:shellcheck@0.11" {
		t.Fatalf("Add of a loose pin = %+v, %v; want it locked at 0.11.0", l, err)
	}
	apply(t, d, p)
	f := d.Releases.(*forge)
	for _, version := range []string{"0.11.1", "0.12.0", "0.13.0-rc.1"} {
		shellcheck(t, f, version, true)
	}
	f.pre["koalaman/shellcheck v0.13.0-rc.1"] = true
	return d
}

// lockedAt gives the version kit.lock holds of kit:shellcheck, and the pin kit.yml holds.
func lockedAt(t *testing.T, d Desk) (string, string) {
	t.Helper()
	r := open(t, d)
	return r.Lock.Pins["kit:shellcheck"].Version, r.Pins[0].String()
}

func TestRelockKeepsAVersionThePinStillAllows(t *testing.T) {
	d := loose(t)
	p, err := Relock(ctx, d, open(t, d), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Operations) != 0 {
		t.Errorf("Relock of a lock its pins still allow has %d steps; want none", len(p.Operations))
	}
	// A pin that no longer allows the locked version takes the newest it does.
	d.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:shellcheck@0.12\n"), 0o644)
	p, err = Relock(ctx, d, open(t, d), false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	if version, pin := lockedAt(t, d); version != "0.12.0" || pin != "kit:shellcheck@0.12" {
		t.Errorf("after Relock, kit.lock holds %s of %s; want 0.12.0", version, pin)
	}
	if found := check(t, open(t, d)); len(found) != 0 {
		t.Errorf("the check finds %+v of a loose pin, locked", found)
	}
}

func TestUpgradeMovesToTheNewestAllowed(t *testing.T) {
	d := loose(t)
	p, err := Upgrade(ctx, d, open(t, d), "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Act != "tools upgrade" {
		t.Errorf("the act is %q", p.Act)
	}
	apply(t, d, p)
	if version, pin := lockedAt(t, d); version != "0.11.1" || pin != "kit:shellcheck@0.11" {
		t.Errorf("after Upgrade, kit.lock holds %s of %s; want 0.11.1, and the pin as it was", version, pin)
	}
	if p, err := Upgrade(ctx, d, open(t, d), "shellcheck", false, false); err != nil || len(p.Operations) != 0 {
		t.Errorf("Upgrade of what is at the newest it allows = %d steps, %v; want none", len(p.Operations), err)
	}
	// An exact pin allows one version, and so does not move.
	d.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:shellcheck@0.11.1\n"), 0o644)
	if p, err := Upgrade(ctx, d, open(t, d), "kit:shellcheck", false, false); err != nil || len(p.Operations) != 1 {
		t.Errorf("Upgrade of an exact pin = %d steps, %v; want only kit.lock's pin written", len(p.Operations), err)
	}
}

func TestUpgradeBumpMovesThePin(t *testing.T) {
	d := loose(t)
	p, err := Upgrade(ctx, d, open(t, d), "kit:shellcheck", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Act != "tools upgrade --bump kit:shellcheck" {
		t.Errorf("the act is %q", p.Act)
	}
	apply(t, d, p)
	if version, pin := lockedAt(t, d); version != "0.12.0" || pin != "kit:shellcheck@0.12" {
		t.Errorf("after Upgrade --bump, kit.lock holds %s of %s; want 0.12.0, pinned as 0.12", version, pin)
	}
}

func TestOutdatedSaysLockedAllowedAndNewest(t *testing.T) {
	d := loose(t)
	behind, err := Outdated(ctx, d, open(t, d), "")
	if want := []Behind{{"kit:shellcheck@0.11", "0.11.0", "0.11.1", "0.12.0"}}; err != nil || !reflect.DeepEqual(behind, want) {
		t.Errorf("Outdated = %+v, %v; want %+v", behind, err, want)
	}
	p, _ := Upgrade(ctx, d, open(t, d), "", true, false)
	apply(t, d, p)
	if behind, err := Outdated(ctx, d, open(t, d), "shellcheck"); err != nil || len(behind) != 0 {
		t.Errorf("Outdated of a pin at the newest = %+v, %v; want nothing", behind, err)
	}
}

func TestRemoveTakesOutThePinAndItsLockEntry(t *testing.T) {
	d := loose(t)
	d.Files.Write("/r/kit.yml", []byte(kitSource+"# the pins\ntools:\n  - kit:shellcheck@0.11 # lints bin/\n"), 0o644)
	p, err := Remove(ctx, d, open(t, d), "shellcheck")
	if err != nil {
		t.Fatal(err)
	}
	if p.Act != "tools remove kit:shellcheck" {
		t.Errorf("the act is %q", p.Act)
	}
	apply(t, d, p)
	r := open(t, d)
	if len(r.Pins) != 0 || len(r.Lock.Pins) != 0 || r.KitYML != kitSource+"# the pins\ntools: []\n" {
		t.Errorf("after Remove, kit.yml is %q, and kit.lock holds %+v", r.KitYML, r.Lock.Pins)
	}
	if _, err := Remove(ctx, d, r, "kit:shellcheck"); err == nil || err.Error() != "kit.yml pins no kit:shellcheck: kit tools lists the pins" {
		t.Errorf("Remove of what is not pinned gave %v", err)
	}
}

func TestWhyNamesThePinOfAProgram(t *testing.T) {
	d := loose(t)
	r := open(t, d)
	if pin, err := Why(r, "shellcheck"); err != nil || pin.String() != "kit:shellcheck@0.11" {
		t.Errorf("Why(shellcheck) = %v, %v; want kit:shellcheck@0.11", pin, err)
	}
	if _, err := Why(r, "lychee"); err == nil || err.Error() != "no pin puts lychee on the PATH: kit tools lists the pins" {
		t.Errorf("Why of a program no pin holds gave %v", err)
	}
}

func TestNamedRefusesANameTwoPinsCouldMean(t *testing.T) {
	d := loose(t)
	r := open(t, d)
	for _, tool := range []string{"kit:shellcheck", "shellcheck"} {
		if pin, err := Named(r, tool); err != nil || pin.Key() != "kit:shellcheck" {
			t.Errorf("Named(%s) = %v, %v", tool, pin, err)
		}
	}
	if _, err := Named(r, "kit:shellcheck@0.11"); err == nil || err.Error() != "kit:shellcheck@0.11 names a version: name the pin without it, as kit:shellcheck" {
		t.Errorf("Named of a pin with its version gave %v", err)
	}
	r.Pins = append(r.Pins, pinOf(t, "kit:other@1"))
	r.Lock.Pins["kit:other"] = r.Lock.Pins["kit:shellcheck"]
	if _, err := Named(r, "shellcheck"); err == nil ||
		err.Error() != "shellcheck could mean kit:other or kit:shellcheck: name the pin, as kit:other" {
		t.Errorf("Named of a program two pins hold gave %v", err)
	}
}

func TestRemoveSaysThePinOfAProgramThatDoesNotBearItsName(t *testing.T) {
	d := desk(t)
	f := d.Releases.(*forge)
	for url, body := range f.files {
		if rest, ok := strings.CutPrefix(url, "https://github.com/koalaman/shellcheck/releases/download/"); ok {
			tag, name, _ := strings.Cut(rest, "/")
			f.release("me/lint", tag, name, body, true)
		}
	}
	entry := "        tag: v{version}\n        program: shellcheck-v{version}/shellcheck\n        files:\n" +
		"          darwin/arm64: shellcheck-v{version}.darwin.aarch64.tar.gz\n          darwin/amd64: shellcheck-v{version}.darwin.x86_64.tar.gz\n" +
		"          linux/arm64: shellcheck-v{version}.linux.aarch64.tar.gz\n          linux/amd64: shellcheck-v{version}.linux.x86_64.tar.gz\n"
	d.Files.Write("/r/kit.yml", []byte("sources:\n  mine:\n    kind: github\n    entries:\n      me/lint:\n"+entry), 0o644)
	p, _, err := Add(ctx, d, open(t, d), "mine:me/lint@0.11.0", false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	p, err = Remove(ctx, d, open(t, d), "shellcheck")
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := p.Doc(ctx)
	if len(doc.Steps) == 0 || !strings.Contains(strings.Join(doc.Steps[0].Detail, "\n"), "shellcheck is a program of mine:me/lint") {
		t.Errorf("Remove's plan is %+v; want it to say which pin shellcheck is a program of", doc.Steps)
	}
}

// unlisted is a source that cannot list its tools' versions, as aqua's entry of glab cannot.
type unlisted struct{ sources.Source }

func (unlisted) Versions(context.Context, string) ([]string, error) {
	return nil, sources.ErrCannotList
}

func TestASourceThatCannotListTakesAnExactVersionAlone(t *testing.T) {
	d := desk(t)
	r := open(t, d)
	r.Sources["kit"] = unlisted{r.Sources["kit"]}
	for _, text := range []string{"kit:shellcheck@0.11", "kit:shellcheck", "kit:shellcheck@latest"} {
		if _, _, err := Add(ctx, d, r, text, false); err == nil || !strings.Contains(err.Error(), sources.ErrCannotList.Error()) {
			t.Errorf("Add(%s) of a source that cannot list gave %v", text, err)
		}
	}
	p, l, err := Add(ctx, d, r, "kit:shellcheck@0.11.0", false)
	if err != nil || l.Version != "0.11.0" {
		t.Fatalf("Add of an exact version = %+v, %v", l, err)
	}
	apply(t, d, p)
	r = open(t, d)
	r.Sources["kit"] = unlisted{r.Sources["kit"]}
	behind, err := Outdated(ctx, d, r, "")
	if want := []Behind{{Pin: "kit:shellcheck@0.11.0", Locked: "0.11.0"}}; err != nil || !reflect.DeepEqual(behind, want) {
		t.Errorf("Outdated of a source that cannot list = %+v, %v; want %+v, its versions unknown", behind, err, want)
	}
	if _, err := Upgrade(ctx, d, r, "kit:shellcheck", true, false); err == nil || !strings.Contains(err.Error(), sources.ErrCannotList.Error()) {
		t.Errorf("Upgrade --bump of a source that cannot list gave %v", err)
	}
}

func TestUnpinKeepsTheRestAndRefusesWhatIsNoListOfPins(t *testing.T) {
	text := kitSource + "tools:\n  - kit:lychee@1 # links\n  - pin: kit:shellcheck@0.11\n"
	if got, err := Unpin(text, pinOf(t, "kit:shellcheck@0.11")); err != nil || got != kitSource+"tools:\n  - kit:lychee@1 # links\n" {
		t.Errorf("Unpin = %q, %v", got, err)
	}
	if got, err := Unpin(text, pinOf(t, "kit:other@1")); err != nil || got != text {
		t.Errorf("Unpin of what is not pinned = %q, %v; want the text as it was", got, err)
	}
	// The last pin out, a comment on the line of tools: goes above it, where an empty list leaves it readable.
	got, err := Unpin(kitSource+"tools: # the pins\n  - kit:lychee@1\n", pinOf(t, "kit:lychee@1"))
	if err != nil || got != kitSource+"# the pins\ntools: []\n" {
		t.Errorf("Unpin of the last pin = %q, %v", got, err)
	}
	if _, _, err := sources.ReadConfigs(data.Source{Name: "kit.yml", Text: []byte(got)}); err != nil {
		t.Errorf("kit.yml with its last pin out does not read: %v", err)
	}
	if _, err := Unpin("[a]\n", pinOf(t, "kit:other@1")); err == nil {
		t.Error("Unpin of a kit.yml that is no mapping gave no error")
	}
}

func TestUpgradeAndOutdatedSayWhatTheyCannotDo(t *testing.T) {
	d := loose(t)
	r := open(t, d)
	if _, err := Named(r, "kit:"); err == nil {
		t.Error("Named of a pin with no id gave no error")
	}
	if _, err := Upgrade(ctx, d, r, "lychee", false, false); err == nil || !strings.Contains(err.Error(), "no pin puts lychee") {
		t.Errorf("Upgrade of what no pin holds gave %v", err)
	}
	if _, err := Outdated(ctx, d, r, "lychee"); err == nil || !strings.Contains(err.Error(), "no pin puts lychee") {
		t.Errorf("Outdated of what no pin holds gave %v", err)
	}
	if _, err := Remove(ctx, d, r, "lychee"); err == nil || !strings.Contains(err.Error(), "no pin puts lychee") {
		t.Errorf("Remove of what no pin holds gave %v", err)
	}
	// A pin that allows no release the source lists.
	stale := r
	stale.Pins = []sources.Pin{pinOf(t, "kit:shellcheck@0.9")}
	if _, err := Upgrade(ctx, d, stale, "", false, false); err == nil || err.Error() != "kit:shellcheck@0.9 allows no release of shellcheck: its newest is 0.12.0: "+
		"pin a version it allows, or kit tools upgrade --bump kit:shellcheck moves the pin" {
		t.Errorf("Upgrade of a pin that allows no release gave %v", err)
	}
	// A pin whose source holds nothing of it.
	stale.Pins = []sources.Pin{pinOf(t, "kit:mystery@1")}
	if _, err := Outdated(ctx, d, stale, ""); err == nil || !strings.Contains(err.Error(), "kit's list holds no mystery") {
		t.Errorf("Outdated of a pin its source does not hold gave %v", err)
	}
	if _, err := Upgrade(ctx, d, stale, "", false, false); err == nil || !strings.Contains(err.Error(), "kit's list holds no mystery") {
		t.Errorf("Upgrade of a pin its source does not hold gave %v", err)
	}
	// A release that lacks a platform's file.
	delete(d.Releases.(*forge).files, address("koalaman/shellcheck", "v0.11.1", "shellcheck-v0.11.1.linux.aarch64.tar.gz"))
	if _, err := Upgrade(ctx, d, r, "", false, false); err == nil || !strings.Contains(err.Error(), "for linux/arm64") {
		t.Errorf("Upgrade to a release that lacks a file gave %v", err)
	}
	shellcheck(t, d.Releases.(*forge), "0.11.1", true)
	// A kit.yml kit cannot write.
	broken := r
	broken.KitYML = "[a]\n"
	if _, err := Upgrade(ctx, d, broken, "", true, false); err == nil {
		t.Error("Upgrade --bump of a kit.yml that is no mapping gave no error")
	}
	if _, err := Remove(ctx, d, broken, "shellcheck"); err == nil {
		t.Error("Remove from a kit.yml that is no mapping gave no error")
	}
	// Two pins of one program.
	clash := open(t, d)
	clash.Lock.Pins["kit:other"] = clash.Lock.Pins["kit:shellcheck"]
	if _, err := Upgrade(ctx, d, clash, "kit:shellcheck", false, false); err == nil || !strings.Contains(err.Error(), "is both kit:other's and kit:shellcheck's") {
		t.Errorf("Upgrade with two pins of one program gave %v", err)
	}
	// An exact pin is behind where a newer release is.
	d.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:shellcheck@0.11.0\n"), 0o644)
	behind, err := Outdated(ctx, d, open(t, d), "")
	if want := []Behind{{"kit:shellcheck@0.11.0", "0.11.0", "0.11.0", "0.12.0"}}; err != nil || !reflect.DeepEqual(behind, want) {
		t.Errorf("Outdated of an exact pin = %+v, %v; want %+v", behind, err, want)
	}
}

func TestALoosePinNeverKeepsAPreReleaseLocked(t *testing.T) {
	// The check holds a loose pin to releases alone; the lock must too, or kit tools lock would keep what the check
	// tells it to make again.
	d := loose(t)
	d.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:shellcheck@0.13.0-rc.1\n"), 0o644)
	p, err := Relock(ctx, d, open(t, d), false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	shellcheck(t, d.Releases.(*forge), "0.13.0", true)
	d.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:shellcheck@0.13\n"), 0o644)
	p, err = Relock(ctx, d, open(t, d), false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	if version, _ := lockedAt(t, d); version != "0.13.0" {
		t.Errorf("after Relock of kit:shellcheck@0.13, kit.lock holds %s; want 0.13.0, a release", version)
	}
}

// empty is a source that lists no version of its tools, and says nothing of why.
type empty struct{ sources.Source }

func (empty) Versions(context.Context, string) ([]string, error) { return nil, nil }

func TestASourceThatListsNoVersionIsRefusedAndSaysTheFix(t *testing.T) {
	d := desk(t)
	r := open(t, d)
	r.Sources["kit"] = empty{r.Sources["kit"]}
	if _, _, err := Add(ctx, d, r, "kit:shellcheck@0.11", false); err == nil ||
		err.Error() != "kit:shellcheck@0.11 allows no release of shellcheck: the source kit lists none: pin a version it holds, as kit:shellcheck@1.2.3" {
		t.Errorf("Add from a source that lists nothing gave %v", err)
	}
}

func TestThePlanSaysTheVersionItLocksAndWhichPinAProgramIs(t *testing.T) {
	d := loose(t)
	p, err := Upgrade(ctx, d, open(t, d), "shellcheck", false, false)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := p.Doc(ctx)
	if len(doc.Steps) != 1 || doc.Steps[0].Detail[0] != "kit:shellcheck@0.11 at 0.11.1, which was 0.11.0, for each platform:" {
		t.Errorf("Upgrade's plan is %+v; want the version it locks, and the one it was", doc.Steps)
	}
	// Where kit.yml does not change, the line of a program's pin goes on the step there is.
	r := open(t, d)
	r.Pins[0].ID = "me/lint"
	r.Lock.Pins["kit:me/lint"] = r.Lock.Pins["kit:shellcheck"]
	_, said, _ := named(r, "shellcheck")
	ops, _ := r.writes(d, r.KitYML, nil, said, Lock{Version: 2, Pins: map[string]Locked{}})
	doc, _ = plan.Plan{Operations: ops}.Doc(ctx)
	if len(doc.Steps) != 1 || len(doc.Steps[0].Detail) == 0 || doc.Steps[0].Detail[0] != "shellcheck is a program of kit:me/lint" {
		t.Errorf("writes with kit.yml as it was gave %+v", doc.Steps)
	}
}

func TestUpgradeBumpOfEveryPinPassesOverASourceThatCannotList(t *testing.T) {
	d := desk(t)
	p, _, err := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	r := open(t, d)
	r.Sources["kit"] = unlisted{r.Sources["kit"]}
	if p, err := Upgrade(ctx, d, r, "", true, false); err != nil || len(p.Operations) != 0 {
		t.Errorf("Upgrade --bump of every pin = %d steps, %v; want none, and no error", len(p.Operations), err)
	}
	behind, _ := Outdated(ctx, d, r, "")
	if len(behind) != 1 || behind[0].Said() != "kit:shellcheck@0.11.0 stays at 0.11.0: its source cannot list its versions" ||
		behind[0].Row() != [4]string{"kit:shellcheck@0.11.0", "0.11.0", "-", "its source cannot list its versions"} {
		t.Errorf("Outdated of a source that cannot list = %+v", behind)
	}
}

func TestBehindSaysWhereAPinStands(t *testing.T) {
	for _, c := range []struct {
		b    Behind
		said string
	}{
		{Behind{"kit:a@1.2.3", "1.2.3", "1.2.3", "1.3.0"}, "kit:a@1.2.3 is at 1.2.3, the one version it allows; 1.3.0 is out: kit tools upgrade --bump kit:a moves the pin"},
		{Behind{"kit:a@1.2", "1.2.0", "1.2.1", "1.3.0"}, "kit:a@1.2 is at 1.2.0; it allows 1.2.1, and 1.3.0 is out: kit tools upgrade kit:a moves the lock"},
		{Behind{"kit:a@1.2", "1.2.1", "1.2.1", "1.3.0"}, "kit:a@1.2 is at 1.2.1, the newest it allows; 1.3.0 is out: kit tools upgrade --bump kit:a moves the pin"},
	} {
		if got := c.b.Said(); got != c.said {
			t.Errorf("Said() = %q; want %q", got, c.said)
		}
		if got := c.b.Row(); got != [4]string{c.b.Pin, c.b.Locked, c.b.Allowed, c.b.Newest} {
			t.Errorf("Row() = %q", got)
		}
	}
}
