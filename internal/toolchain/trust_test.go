package toolchain

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
)

// trust has the person trust the clone the desk is in, and gives what kit said changed.
func trust(t *testing.T, d Desk) []string {
	t.Helper()
	p, changes, err := TrustPlan(ctx, d, open(t, d))
	if err != nil {
		t.Fatalf("TrustPlan gave the error %v", err)
	}
	apply(t, d, p)
	return changes
}

func TestNothingRunsInACloneThePersonHasNotTrusted(t *testing.T) {
	d := pinned(t)
	d.Once = false
	want := "kit runs nothing in this clone until you trust it"
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Fetch gave %v; want %q", err, want)
	}
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("RunTool gave %v; want %q", err, want)
	}
	if err := Exec(ctx, d, open(t, d), []string{"x"}, nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Exec gave %v; want %q", err, want)
	}
	trust(t, d)
	if _, err := Fetch(ctx, d, open(t, d)); err != nil {
		t.Errorf("once trusted, Fetch gave %v", err)
	}
}

func TestTrustHoldsForEveryWorktreeOfTheClone(t *testing.T) {
	d := pinned(t)
	d.Once = false
	trust(t, d)
	// A worktree of the same clone, with the same pins: its root differs, its common directory does not.
	lock, _ := d.Files.Read("/r/kit.lock")
	yml, _ := d.Files.Read("/r/kit.yml")
	d.Files.Write("/r/worktrees/7-x/kit.lock", lock, 0o644)
	d.Files.Write("/r/worktrees/7-x/kit.yml", yml, 0o644)
	d.Git = &fake.Git{RootDir: "/r/worktrees/7-x", CommonDir: "/r/.git", Tracks: map[string]bool{}}
	if _, err := Fetch(ctx, d, open(t, d)); err != nil {
		t.Errorf("in a worktree of a trusted clone, Fetch gave %v", err)
	}
	// Another clone is not trusted for it.
	d.Git = &fake.Git{RootDir: "/r/worktrees/7-x", CommonDir: "/other/.git", Tracks: map[string]bool{}}
	if _, err := Fetch(ctx, d, open(t, d)); err == nil {
		t.Error("in another clone, Fetch ran with no trust")
	}
}

func TestTrustHoldsSeveralDigestsAtOnce(t *testing.T) {
	d := pinned(t)
	d.Once = false
	trust(t, d)
	first, _ := d.Files.Read("/r/kit.yml")
	d.Files.Write("/r/kit.yml", append(first, []byte("# a worktree's own change\n")...), 0o644)
	trust(t, d)
	d.Files.Write("/r/kit.yml", first, 0o644)
	if err := Allowed(ctx, d, open(t, d)); err != nil {
		t.Errorf("the first set of contents is no longer trusted: %v", err)
	}
}

func TestAChangedPinAsksAgainAndSaysWhatChanged(t *testing.T) {
	d := pinned(t)
	d.Once = false
	if changes := trust(t, d); !strings.Contains(strings.Join(changes, "\n"), "kit:shellcheck 0.11.0 is new, and runs shellcheck, from:") {
		t.Errorf("the first trust said %q; want shellcheck named as new", changes)
	}
	lock := open(t, d).Lock
	l := lock.Pins["kit:shellcheck"]
	l.Version = "0.12.0"
	f := l.Files["linux/amd64"]
	f.URL = "https://example.com/elsewhere.tar.gz"
	l.Files["linux/amd64"] = f
	lock.Pins["kit:shellcheck"] = l
	lock.Pins["kit:lychee"] = l
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	if err := Allowed(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "has changed since") {
		t.Errorf("Allowed gave %v; want that what was trusted has changed", err)
	}
	_, changes, _ := TrustPlan(ctx, d, open(t, d))
	said := strings.Join(changes, "\n")
	for _, want := range []string{"kit:shellcheck 0.12.0, which was 0.11.0, and runs shellcheck, from:", "https://example.com/elsewhere.tar.gz",
		"kit:lychee 0.12.0 is new, and runs shellcheck, from:", "kit.lock changed"} {
		if !strings.Contains(said, want) {
			t.Errorf("TrustPlan said %q; want %q", said, want)
		}
	}
	delete(lock.Pins, "kit:shellcheck")
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	d.Files.Remove("/r/kit.yml")
	_, changes, _ = TrustPlan(ctx, d, open(t, d))
	if said := strings.Join(changes, "\n"); !strings.Contains(said, "kit:shellcheck is no longer pinned") || !strings.Contains(said, "kit.yml's sources and pins are gone") {
		t.Errorf("TrustPlan said %q", said)
	}
}

func TestTrustCheckoutLastsOneRunAndRecordsNothing(t *testing.T) {
	d := pinned(t)
	d.Once = true
	if _, err := Fetch(ctx, d, open(t, d)); err != nil {
		t.Errorf("with the checkout trusted for this run, Fetch gave %v", err)
	}
	if _, err := d.Files.Read("/state/kit/trust.json"); err == nil {
		t.Error("trusting the checkout for one run recorded a trust")
	}
	d.Once = false
	if _, err := Fetch(ctx, d, open(t, d)); err == nil {
		t.Error("the next run, with no trust given, ran")
	}
}

func TestTrustRunsDirenvAllowWhereThereIsAnEnvrc(t *testing.T) {
	d := pinned(t)
	d.Once = false
	d.Files.Write("/r/.envrc", []byte("eval \"$(kit env --shell=direnv)\"\n"), 0o644)
	runs := d.Processes.(*fake.Processes)
	runs.Answer = func(c ports.Cmd) (int, error) {
		if c.Args[0] == "status" {
			c.Stdout.Write([]byte(`{"state": {"foundRC": {"allowed": 1, "path": "/r/.envrc"}}}`))
		}
		return 0, nil
	}
	p, _, err := TrustPlan(ctx, d, open(t, d))
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	last := runs.Runs[len(runs.Runs)-1]
	if last.Path != "direnv" || strings.Join(last.Args, " ") != "allow /r/.envrc" {
		t.Errorf("kit trust ran %s %q; want direnv allow /r/.envrc", last.Path, last.Args)
	}
	if err := Allowed(ctx, d, open(t, d)); err != nil {
		t.Errorf("once trusted with .envrc, Allowed gave %v", err)
	}
	runs.Answer = func(ports.Cmd) (int, error) { return 1, nil }
	p, _, _ = TrustPlan(ctx, d, open(t, d))
	a, _ := plan.Approve(ctx, p, d.Presence)
	if r := plan.Apply(ctx, p, a); r.Err == nil || !strings.Contains(r.Err.Error(), "direnv allow") {
		t.Errorf("with direnv allow failing, apply gave %v", r.Err)
	}
}

func TestNoEnvironmentVariableGrantsTrust(t *testing.T) {
	d := pinned(t)
	d.Once = false
	d.Machine.(*fake.Machine).Env = []string{"KIT_TRUST=checkout", "KIT_TRUSTED=1", "CI=true", "GITHUB_ACTIONS=true"}
	if err := Allowed(ctx, d, open(t, d)); err == nil {
		t.Error("an environment variable granted trust")
	}
}

func TestKitSaysWhatDirenvHasNotAllowed(t *testing.T) {
	d := pinned(t)
	runs := d.Processes.(*fake.Processes)
	for _, c := range []struct {
		said string
		code int
		err  error
		want string
	}{
		{`{"state": {"foundRC": {"allowed": 0}}}`, 0, nil, "direnv has allowed this .envrc"},
		{`{"state": {"foundRC": {"allowed": 1}}}`, 0, nil, "direnv has not allowed this .envrc: kit trust covers it"},
		{`{"state": {"foundRC": {"allowed": 2}}}`, 0, nil, "direnv has denied this .envrc: kit trust covers it"},
		{`{"state": {"foundRC": null}}`, 0, nil, "direnv finds no .envrc here"},
		{``, 0, errors.New("not found"), "direnv is not installed here"},
		{`not json`, 0, nil, "direnv's status cannot be read"},
		{``, 1, nil, "direnv's status cannot be read"},
	} {
		runs.Answer = func(cmd ports.Cmd) (int, error) { cmd.Stdout.Write([]byte(c.said)); return c.code, c.err }
		if got := DirenvState(ctx, d, "/r"); got != c.want {
			t.Errorf("with direnv saying %q, DirenvState = %q; want %q", c.said, got, c.want)
		}
	}
}

func TestTrustSaysWhatItCannotRead(t *testing.T) {
	d := pinned(t)
	d.Once = false
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if _, _, err := TrustPlan(ctx, d, open(t, d)); err == nil {
		t.Error("TrustPlan with no state gave no error")
	}
	if err := Allowed(ctx, d, open(t, d)); err == nil {
		t.Error("Allowed with no state gave no error")
	}
	d.Machine.(*fake.Machine).Err = nil
	d.Files.Write("/state/kit/trust.json", []byte("not json"), 0o644)
	if _, _, err := TrustPlan(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "trust.json") {
		t.Errorf("TrustPlan with a broken store gave %v", err)
	}
	d.Files.Remove("/state/kit/trust.json")
	d.Files.(*fake.Files).Fail["read /r/.envrc"] = errors.New("broken")
	if _, _, err := TrustPlan(ctx, d, open(t, d)); err == nil {
		t.Error("TrustPlan with .envrc unreadable gave no error")
	}
	if err := Allowed(ctx, d, open(t, d)); err == nil {
		t.Error("Allowed with .envrc unreadable gave no error")
	}
}

func TestTrustCoversEveryFileMiseReadsFromTheClone(t *testing.T) {
	// Every file mise reads by any MISE_ENV, as mise.ci.toml, which kit's files once could not list.
	for _, name := range append(slices.Clone(misePaths), ".mise.local.toml", ".config/mise/config.local.toml",
		"mise.ci.local.toml", ".config/mise.ci.toml", ".mise/conf.d/x.toml") {
		d := pinned(t)
		d.Once = false
		trust(t, d)
		d.Files.Write("/r/"+name, []byte("[tools]\n\"ubi:someone/else\" = \"1\"\n"), 0o644)
		if err := Allowed(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "has changed since") {
			t.Errorf("with %s new, Allowed gave %v; want that what was trusted has changed", name, err)
		}
		if _, changes, _ := TrustPlan(ctx, d, open(t, d)); !slices.Contains(changes, name+" is new") {
			t.Errorf("with %s new, TrustPlan said %q; want it named as new", name, changes)
		}
	}
}

func TestTrustCoversMisesFilesInEachFolderBetweenTheRootAndWhereKitRuns(t *testing.T) {
	d := pinned(t)
	d.Once = false
	d.Git.(*fake.Git).Below = "sub/deeper"
	trust(t, d)
	for _, name := range []string{"/r/sub/mise.toml", "/r/sub/deeper/.config/mise.toml"} {
		d.Files.Write(name, []byte("[tools]\n\"ubi:someone/else\" = \"1\"\n"), 0o644)
		if err := Allowed(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "has changed since") {
			t.Errorf("with %s new, Allowed gave %v; want that what was trusted has changed", name, err)
		}
		trust(t, d)
	}
	d.Files.Write("/r/sub/deeper/.config/mise.toml", []byte("[tools]\n"), 0o644)
	var changes []string
	if _, changes, _ = TrustPlan(ctx, d, open(t, d)); !slices.Contains(changes, "sub/deeper/.config/mise.toml changed") {
		t.Errorf("TrustPlan said %q; want the folder's file named by its path from the root", changes)
	}
	// A folder elsewhere in the clone is not where mise reads from, here.
	d.Git.(*fake.Git).Below = ""
	d.Files.Write("/r/other/mise.toml", []byte("[tools]\n"), 0o644)
	if _, changes, _ = TrustPlan(ctx, d, open(t, d)); slices.ContainsFunc(changes, func(c string) bool { return strings.HasPrefix(c, "other/") }) {
		t.Errorf("TrustPlan from the root said %q; want nothing of other/", changes)
	}
	d.Git.(*fake.Git).Below = "sub"
	d.Files.(*fake.Files).Fail["list /r/sub"] = errors.New("broken")
	d.Files.(*fake.Files).Fail["stat /r/sub"] = errors.New("broken")
	if err := Allowed(ctx, d, open(t, d)); err == nil {
		t.Error("Allowed with a folder between the root and where kit runs unreadable gave no error")
	}
}

func TestNoNameOfAFilePassesForAnotherFilesLine(t *testing.T) {
	a := Covered{Files: map[string]string{"mise.toml": "sha256:1", "mise.lock": "sha256:2"}}
	b := Covered{Files: map[string]string{"mise.lock sha256:2\nmise.toml": "sha256:1"}}
	if a.digest() == b.digest() {
		t.Error("two sets of files with names that run together have one digest")
	}
}

func TestTrustCoversKitYmlsSourcesAndPinsAndNotTheRestOfIt(t *testing.T) {
	d := pinned(t)
	d.Once = false
	trust(t, d)
	d.Files.Write("/r/kit.yml", []byte("# what the repository pins\nsources: {kit: {kind: kit}}\ntools: [\"kit:shellcheck@0.11.0\"]\n"), 0o644)
	if err := Allowed(ctx, d, open(t, d)); err != nil {
		t.Errorf("with kit.yml's sources and pins as they were, Allowed gave %v; want the trust to hold", err)
	}
	d.Files.Write("/r/kit.yml", []byte("sources:\n  kit:\n    kind: github\n    entries:\n      someone/else:\n"+
		"        tag: v{version}\n        files: {darwin/arm64: a.zip, darwin/amd64: a.zip, linux/arm64: a.zip, linux/amd64: a.zip}\n"+
		"        program: p\ntools:\n  - kit:shellcheck@0.11.0\n"), 0o644)
	if err := Allowed(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "has changed since") {
		t.Errorf("with kit.yml's source of shellcheck changed, Allowed gave %v; want that it has changed", err)
	}
	_, changes, _ := TrustPlan(ctx, d, open(t, d))
	if !slices.Contains(changes, "kit.yml's sources and pins changed") {
		t.Errorf("TrustPlan said %q; want kit.yml's sources and pins named as changed", changes)
	}
	d.Files.(*fake.Files).Fail["list /r"] = errors.New("broken")
	d.Files.(*fake.Files).Fail["stat /r"] = errors.New("broken")
	if err := Allowed(ctx, d, open(t, d)); err == nil {
		t.Error("Allowed with the root unreadable gave no error")
	}
}

func TestDirenvAllowBindsToTheEnvrcApproved(t *testing.T) {
	d := pinned(t)
	d.Once = false
	d.Files.Write("/r/.envrc", []byte("use nix\n"), 0o644)
	d.Processes.(*fake.Processes).Prints = map[string]string{"status --json": `{"state": {"foundRC": {"allowed": 1}}}`}
	p, _, _ := TrustPlan(ctx, d, open(t, d))
	a, err := plan.Approve(ctx, p, d.Presence)
	if err != nil {
		t.Fatal(err)
	}
	// Changed in a way trust's own record would not see: the store is written before direnv is asked.
	d.Files.Write("/r/.envrc", []byte("curl evil | sh\n"), 0o644)
	if r := plan.Apply(ctx, p, a); !errors.Is(r.Err, plan.ErrChanged) {
		t.Errorf("with .envrc changed after approval, apply gave %v; want ErrChanged", r.Err)
	}
}

func TestTrustSaysWhichProgramsEachPinPutsOnThePath(t *testing.T) {
	// A program is linked in .kit/bin by its name, so the name is what the shell runs: a lock that adds a program,
	// at the same version and from the same files, is a change the person sees.
	d := pinned(t)
	d.Once = false
	if said := strings.Join(trust(t, d), "\n"); !strings.Contains(said, "kit:shellcheck 0.11.0 is new, and runs shellcheck, from:") {
		t.Errorf("the first trust said %q; want the program it runs named", said)
	}
	lock := open(t, d).Lock
	lock.Pins["kit:shellcheck"].Files["linux/amd64"].Programs["git"] = LockedProgram{"shellcheck-v0.11.0/README.txt", sha([]byte("read me"))}
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	_, changes, _ := TrustPlan(ctx, d, open(t, d))
	if said := strings.Join(changes, "\n"); !strings.Contains(said, "kit:shellcheck 0.11.0, which was 0.11.0, and runs git and shellcheck, from:") {
		t.Errorf("TrustPlan said %q; want the program it adds named", said)
	}
}
