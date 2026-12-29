package toolchain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
	"github.com/empowerite/kit/internal/sources"
)

// now is the time the desks of these tests say it is.
var now = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

// desk gives a desk at /r/sub of a clone at /r, whose kit.yml names kit's list as the source kit, and whose forge
// holds shellcheck 0.11.0 as kit's list names it.
func desk(t *testing.T) Desk {
	t.Helper()
	f := newForge()
	shellcheck(t, f, "0.11.0", true)
	files := fake.NewFiles()
	files.Write("/r/kit.yml", []byte(kitSource), 0o644)
	return Desk{Dir: "/r/sub", Files: files, Git: &fake.Git{RootDir: "/r", CommonDir: "/r/.git", Tracks: map[string]bool{}},
		Releases: f, Downloads: f, Presence: &fake.Presence{Proof: ports.Proof{Kind: "owner"}}, Clock: &fake.Clock{T: now}}
}

func open(t *testing.T, d Desk) Repo {
	t.Helper()
	r, err := Open(ctx, d)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	return r
}

func apply(t *testing.T, d Desk, p plan.Plan) {
	t.Helper()
	a, err := plan.Approve(ctx, p, d.Presence)
	if err != nil {
		t.Fatal(err)
	}
	if r := plan.Apply(ctx, p, a); r.Err != nil {
		t.Fatal(r.Err)
	}
}

func TestOpenFindsTheRootFromASubdirectoryAndReadsNothingThatIsNotThere(t *testing.T) {
	d := desk(t)
	r := open(t, d)
	if r.Root != "/r" || r.Common != "/r/.git" || r.Pins != nil || len(r.Lock.Pins) != 0 || r.KitYML != kitSource ||
		len(r.Configs) != 1 || r.Sources["kit"].Kind() != "kit" {
		t.Errorf("Open = %+v; want the clone at /r, with the source kit and nothing pinned", r)
	}
	d.Files.Remove("/r/kit.yml")
	if r := open(t, d); r.KitYML != "" || r.Configs != nil || len(r.Sources) != 0 {
		t.Errorf("Open with no kit.yml = %+v; want nothing read", r)
	}
}

func TestOpenSaysWhatItCannotRead(t *testing.T) {
	for _, c := range []struct{ file, text string }{{"/r/kit.yml", "tools: [\n"}, {"/r/kit.lock", "{\"version\": 2, \"pins\": 1}\n"},
		{"/r/kit.lock", "[\n"}} {
		d := desk(t)
		d.Files.Write(c.file, []byte(c.text), 0o644)
		if _, err := Open(ctx, d); err == nil {
			t.Errorf("Open of a broken %s gave no error", c.file)
		}
	}
	d := desk(t)
	d.Files.(*fake.Files).Fail["read /r/kit.yml"] = errors.New("broken")
	if _, err := Open(ctx, d); err == nil || err.Error() != "broken" {
		t.Errorf("Open gave %v; want broken", err)
	}
	delete(d.Files.(*fake.Files).Fail, "read /r/kit.yml")
	d.Files.(*fake.Files).Fail["read /r/kit.lock"] = errors.New("broken")
	if _, err := Open(ctx, d); err == nil || err.Error() != "broken" {
		t.Errorf("Open gave %v; want broken", err)
	}
	d.Git = &fake.Git{Err: errors.New("not a clone")}
	if _, err := Open(ctx, d); err == nil || err.Error() != "not a clone" {
		t.Errorf("Open gave %v; want not a clone", err)
	}
}

func TestAddPinsTheNewestReleaseAndLocksIt(t *testing.T) {
	d := desk(t)
	p, l, err := Add(ctx, d, open(t, d), "kit:shellcheck", false)
	if err != nil {
		t.Fatalf("Add gave the error %v", err)
	}
	if p.Act != "tools add kit:shellcheck@0.11.0" || len(p.Operations) != 2 || l.Version != "0.11.0" {
		t.Errorf("Add = %s with %d steps, %s; want kit:shellcheck@0.11.0 in two steps", p.Act, len(p.Operations), l.Version)
	}
	apply(t, d, p)
	r := open(t, d)
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource+"tools:\n  - kit:shellcheck@0.11.0\n" {
		t.Errorf("kit.yml holds %q", yml)
	}
	if len(r.Pins) != 1 || r.Pins[0].Version != "0.11.0" || len(check(t, r)) != 0 {
		t.Errorf("after Add, the repository pins %+v, and the check finds %+v", r.Pins, check(t, r))
	}
	// Added again, nothing changes, so the plan has no step.
	if p, _, _ := Add(ctx, d, r, "kit:shellcheck@0.11.0", false); len(p.Operations) != 0 {
		t.Errorf("Add of what is pinned already has %d steps; want none", len(p.Operations))
	}
}

func TestAddRefusesWhatItCannotPin(t *testing.T) {
	d := desk(t)
	r := open(t, d)
	for _, c := range []struct{ tool, want string }{
		{"kit:mystery", "kit's list holds no mystery"},
		{"kit:mystery@1", "kit's list holds no mystery"},
		{"kit:mystery@1.0.0", "kit's list holds no mystery"},
		{"kit:shellcheck@9.9.9", "has no release v9.9.9"},
		{"kit:shellcheck@9", "kit:shellcheck@9 allows no release of shellcheck: its newest is 0.11.0"},
		{"kit:shellcheck@1.x", `kit:shellcheck@1.x: "1.x" is no version kit takes`},
		{"shellcheck", "shellcheck: a pin names its source"},
		{"aqua:koalaman/shellcheck@0.11.0", "aqua:koalaman/shellcheck@0.11.0 names the source aqua, and kit.yml's sources: names no aqua: " +
			"name it there once, with its kind and its settings"},
	} {
		if _, _, err := Add(ctx, d, r, c.tool, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Add(%s) gave %v; want %q", c.tool, err, c.want)
		}
	}
	other := newForge()
	other.release("koalaman/shellcheck", "release-0.11.0", "x", nil, false)
	d.Releases = other
	if _, _, err := Add(ctx, d, open(t, d), "kit:shellcheck", false); err == nil || !strings.Contains(err.Error(), "has a tag that v{version} names") {
		t.Errorf("Add of tags the entry does not name gave %v", err)
	}
	d.Releases = newForge()
	if _, _, err := Add(ctx, d, open(t, d), "kit:shellcheck", false); err == nil || !strings.Contains(err.Error(), "has no release") {
		t.Errorf("Add with no newest release gave %v", err)
	}
	d = desk(t)
	r = open(t, d)
	r.KitYML = "[a, b]\n"
	if _, _, err := Add(ctx, d, r, "kit:shellcheck@0.11.0", false); err == nil {
		t.Error("Add into a kit.yml that is not a mapping gave no error")
	}
}

func TestLockLocksEveryPinAgain(t *testing.T) {
	d := desk(t)
	p, _, _ := Add(ctx, d, open(t, d), "kit:shellcheck", false)
	apply(t, d, p)
	d.Files.Write("/r/kit.lock", []byte("{\"version\": 2, \"pins\": {}}\n"), 0o644)
	r := open(t, d)
	p, err := Relock(ctx, d, r, false)
	if err != nil || p.Act != "tools lock" || len(p.Operations) != 1 {
		t.Fatalf("Relock = %+v, %v; want one step", p, err)
	}
	apply(t, d, p)
	r = open(t, d)
	if found := check(t, r); len(found) != 0 {
		t.Errorf("after Relock, the check finds %+v", found)
	}
	r.Pins = append(r.Pins, pinOf(t, "kit:mystery@1"))
	if _, err := Relock(ctx, d, r, false); err == nil || !strings.Contains(err.Error(), "kit's list holds no mystery") {
		t.Errorf("Relock of a pin its source does not hold gave %v", err)
	}
	r.Sources = map[string]sources.Source{"kit": broken{read: true}}
	if _, err := Relock(ctx, d, r, false); err == nil || !strings.Contains(err.Error(), "the source is away") {
		t.Errorf("Relock of a pin whose entry cannot be read gave %v", err)
	}
	r = open(t, d)
	d.Releases.(*forge).fail = errors.New("offline")
	if _, err := Relock(ctx, d, r, false); err == nil {
		t.Error("Relock with the forge away gave no error")
	}
}

func TestAddShowsWhatItPinsAndLocksInFull(t *testing.T) {
	d := desk(t)
	p, _, _ := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false)
	doc, _ := p.Doc(ctx)
	yml, lock := strings.Join(doc.Steps[0].Detail, "\n"), strings.Join(doc.Steps[1].Detail, "\n")
	if yml != "pins kit:shellcheck@0.11.0" {
		t.Errorf("the write of kit.yml says %q", yml)
	}
	for _, want := range []string{"kit:shellcheck@0.11.0, for each platform:", "  linux/amd64  https://github.com/koalaman/shellcheck/releases/download/v0.11.0/",
		"    sha256:", ", confirmed by github"} {
		if !strings.Contains(lock, want) {
			t.Errorf("the write of kit.lock says %q; want %q", lock, want)
		}
	}
	f := newForge()
	shellcheck(t, f, "0.10.0", false)
	d.Releases, d.Downloads = f, f
	p, _, _ = Add(ctx, d, open(t, d), "kit:shellcheck@0.10.0", true)
	doc, _ = p.Doc(ctx)
	if lock := strings.Join(doc.Steps[1].Detail, "\n"); !strings.Contains(lock, "confirmed by nothing: pinned with --unconfirmed") {
		t.Errorf("an unconfirmed pin says %q", lock)
	}
}

func TestAddPutsKitsLineIntoAnEnvrcThatExists(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/.envrc", []byte("use nix\n"), 0o644)
	p, _, _ := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false)
	apply(t, d, p)
	envrc, _ := d.Files.Read("/r/.envrc")
	if string(envrc) != "use nix\n"+region {
		t.Errorf(".envrc holds %q", envrc)
	}
	// Added again, the line is there already: nothing changes.
	if p, _, _ := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false); len(p.Operations) != 0 {
		t.Errorf("Add again has %d steps", len(p.Operations))
	}
	// With no .envrc, kit makes none: whether to use direnv is the repository's choice.
	e := desk(t)
	p, _, _ = Add(ctx, e, open(t, e), "kit:shellcheck@0.11.0", false)
	apply(t, e, p)
	if _, err := e.Files.Read("/r/.envrc"); err == nil {
		t.Error("Add made an .envrc")
	}
	n := desk(t)
	n.Files.Write("/r/.envrc", []byte("use nix"), 0o644)
	p, _, _ = Add(ctx, n, open(t, n), "kit:shellcheck@0.11.0", false)
	apply(t, n, p)
	if envrc, _ := n.Files.Read("/r/.envrc"); string(envrc) != "use nix\n"+region {
		t.Errorf("an .envrc with no last newline holds %q", envrc)
	}
	d.Files.(*fake.Files).Fail["read /r/.envrc"] = errors.New("broken")
	if _, _, err := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false); err == nil {
		t.Error("Add with .envrc unreadable gave no error")
	}
}

func TestAddAndLockRefuseWhereMiseIsInUse(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/.config/mise.toml", []byte("[tools]\nshellcheck = \"0.11.0\"\n"), 0o644)
	r := open(t, d)
	if _, _, err := Add(ctx, d, r, "kit:shellcheck@0.11.0", false); err == nil ||
		err.Error() != "mise is in use here (.config/mise.toml), and one tool manager pins a repository's tools: pin shellcheck in mise's own file" {
		t.Errorf("Add where mise is in use gave %v; want it refused", err)
	}
	if _, err := Relock(ctx, d, r, false); err == nil || !strings.Contains(err.Error(), "mise is in use here") {
		t.Errorf("Relock where mise is in use gave %v; want it refused", err)
	}
	if _, err := Remove(ctx, d, r, "shellcheck"); err == nil || !strings.HasSuffix(err.Error(), "take it out of mise's own file") {
		t.Errorf("Remove where mise is in use gave %v; want it refused", err)
	}
	if _, err := Upgrade(ctx, d, r, "", false, false); err == nil || !strings.HasSuffix(err.Error(), "mise upgrades them") {
		t.Errorf("Upgrade where mise is in use gave %v; want it refused", err)
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource || slices.Contains(d.Files.(*fake.Files).Paths(), "/r/kit.lock") {
		t.Errorf("a refused Add left kit.yml %q, and %q", yml, d.Files.(*fake.Files).Paths())
	}
	d.Files.(*fake.Files).Fail["read /r/aqua.yaml"] = errors.New("broken")
	if _, _, err := Add(ctx, d, r, "kit:shellcheck@0.11.0", false); err == nil || err.Error() != "broken" {
		t.Errorf("Add with a tool manager's file unreadable gave %v", err)
	}
	if _, err := Relock(ctx, d, r, false); err == nil || err.Error() != "broken" {
		t.Errorf("Relock with a tool manager's file unreadable gave %v", err)
	}
}

func TestAddPinsFromAGithubSourceItsSettingsHold(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/kit.yml", []byte("sources:\n  mine:\n    kind: github\n    entries:\n      koalaman/shellcheck:\n"+
		"        tag: v{version}\n        program: shellcheck-v{version}/shellcheck\n        files:\n"+
		"          darwin/arm64: shellcheck-v{version}.darwin.aarch64.tar.gz\n          darwin/amd64: shellcheck-v{version}.darwin.x86_64.tar.gz\n"+
		"          linux/arm64: shellcheck-v{version}.linux.aarch64.tar.gz\n          linux/amd64: shellcheck-v{version}.linux.x86_64.tar.gz\n"), 0o644)
	p, l, err := Add(ctx, d, open(t, d), "mine:koalaman/shellcheck", false)
	if err != nil || l.Version != "0.11.0" || l.Source.Kind != "github" {
		t.Fatalf("Add from a github source = %+v, %v", l, err)
	}
	apply(t, d, p)
	if found := check(t, open(t, d)); len(found) != 0 {
		t.Errorf("after Add, the check finds %+v", found)
	}
	d.Files.Write("/r/kit.yml", []byte("sources:\n  mine:\n    kind: github\n    entries: {}\n"), 0o644)
	if _, err := Open(ctx, d); err != nil {
		t.Errorf("Open of a github source with no entries gave %v", err)
	}
}

func TestAddAndLockRefuseTwoPinsOfOneProgram(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/kit.yml", []byte(kitSource+"  mine:\n    kind: github\n    entries:\n      koalaman/shellcheck:\n"+
		"        tag: v{version}\n        program: shellcheck-v{version}/shellcheck\n        files:\n"+
		"          darwin/arm64: shellcheck-v{version}.darwin.aarch64.tar.gz\n          darwin/amd64: shellcheck-v{version}.darwin.x86_64.tar.gz\n"+
		"          linux/arm64: shellcheck-v{version}.linux.aarch64.tar.gz\n          linux/amd64: shellcheck-v{version}.linux.x86_64.tar.gz\n"+
		"tools:\n  - kit:shellcheck@0.11.0\n"), 0o644)
	p, _, err := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	want := "the program shellcheck is both kit:shellcheck's and mine:koalaman/shellcheck's"
	if _, _, err := Add(ctx, d, open(t, d), "mine:koalaman/shellcheck@0.11.0", false); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Add gave %v; want %q", err, want)
	}
	text, _ := d.Files.Read("/r/kit.yml")
	d.Files.Write("/r/kit.yml", append(text, "  - mine:koalaman/shellcheck@0.11.0\n"...), 0o644)
	if _, err := Relock(ctx, d, open(t, d), false); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Relock gave %v; want %q", err, want)
	}
}

func TestOpenSaysWhatItWouldWriteOfTheFirstShapeAndCannotReadBack(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/kit.yml", []byte("tools:\n  shellcheck: not a version\n"), 0o644)
	_, err := Open(ctx, d)
	var first *sources.FirstShape
	if err == nil || errors.As(err, &first) || !strings.Contains(err.Error(), "kit tools lock writes it so:\n\n  sources:") ||
		!strings.Contains(err.Error(), "and cannot read back what it would write: kit.yml, as kit tools lock would write it:5: ") {
		t.Errorf("Open gave %v; want the lines, and why kit cannot read them back", err)
	}
}
