package works

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
)

var ctx = context.Background()

// world gives a desk in the checkout of o/r at /r, with main out, and a work for each way kit judges one: each
// branch is named for what kit does with it, and its tree, where it has one, is under /r/worktrees.
func world() (Desk, *fake.Git, *fake.Changes) {
	tree := func(branch, head string) ports.Worktree {
		return ports.Worktree{Path: "/r/worktrees/" + branch, Head: head, Branch: branch}
	}
	g := &fake.Git{RootDir: "/r", CommonDir: "/r/.git",
		Trees: []ports.Worktree{{Path: "/r", Head: "m", Branch: "main", Main: true},
			tree("merged", "c1"), tree("closed", "c2"), tree("open", "c3"), tree("dirty", "c4"), tree("unpushed", "c5x"),
			tree("behind", "c6x"), {Path: "/elsewhere/gone", Head: "c7", Branch: "gone", Gone: true}, tree("ignored", "c11"),
			{Path: "/r/worktrees/locked", Head: "c8", Branch: "locked", Locked: true}, tree("none", "c9")},
		Heads: map[string]string{"main": "m", "merged": "c1", "closed": "c2", "open": "c3", "dirty": "c4", "unpushed": "c5x",
			"behind": "c6x", "gone": "c7", "locked": "c8", "none": "c9", "bare": "c10", "ignored": "c11"},
		Dirt: map[string]bool{"/r/worktrees/dirty": true},
		// What kit places in .kit/ is no one's work; an .env may be.
		Ignores: map[string][]string{"/r/worktrees/merged": {".kit/.gitignore", ".kit/bin/shellcheck"},
			"/r/worktrees/ignored": {".kit/.gitignore", ".kit/env", ".kit/mine"}},
		Remotes:  map[string]string{"origin": "git@github.com:o/r.git"},
		Defaults: map[string]string{"origin": "main"}, Tracking: map[string]string{"origin/main": "m2"},
		Fails: map[string]error{}}
	change := func(n int, state, head string) []ports.Change {
		return []ports.Change{{Number: n, State: state, Head: head}}
	}
	c := &fake.Changes{Held: map[string][]ports.Change{
		"o/r merged": change(1, "merged", "c1"), "o/r closed": change(2, "closed", "c2"),
		"o/r open": append(change(3, "open", "c3"), change(30, "closed", "c3")...), "o/r dirty": change(4, "merged", "c4"),
		"o/r unpushed": change(5, "merged", "c5"), "o/r behind": change(6, "merged", "c6"), "o/r gone": change(7, "merged", "c7"),
		"o/r locked": change(8, "merged", "c8"), "o/r bare": change(10, "closed", "c10"), "o/r ignored": change(11, "merged", "c11"),
	}, Comes: map[string][]string{"c6": {"c6x"}}}
	files := fake.NewFiles()
	for _, tree := range []string{"merged", "ignored"} {
		files.Write("/r/worktrees/"+tree+"/.kit/.gitignore", []byte("/.gitignore\n/bin/shellcheck\n/env\n"), 0o444)
	}
	return Desk{Dir: "/r", Files: files, Git: g, Changes: c}, g, c
}

func does(p plan.Plan) []string {
	var said []string
	for _, o := range p.Operations {
		said = append(said, o.Step().Does)
	}
	return said
}

func TestTidySweepsTheWorksWhoseChangeMergedOrClosedAndKeepsTheRest(t *testing.T) {
	d, g, _ := world()
	p, kept, err := Tidy(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"fetch origin, and prune the branches it no longer has",
		"take away git's record of each worktree whose folder is gone",
		"delete the branch bare, at c10, whose change #10 closed",
		// behind's own commit is not its change's head, but the head comes from it, and the forge keeps every head.
		"remove the worktree worktrees/behind, whose change #6 merged",
		"delete the branch behind, at c6x, whose change #6 merged",
		"remove the worktree worktrees/closed, whose change #2 closed",
		"delete the branch closed, at c2, whose change #2 closed",
		"delete the branch gone, at c7, whose change #7 merged",
		"remove the worktree worktrees/merged, whose change #1 merged",
		"delete the branch merged, at c1, whose change #1 merged",
		"bring main up to date with origin/main, where it only moves forward",
	}
	if got := does(p); !reflect.DeepEqual(got, want) {
		t.Errorf("Tidy plans\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantKept := []Kept{{"dirty", "worktrees/dirty", "dirty"}, {"ignored", "worktrees/ignored", "ignored"},
		{"locked", "worktrees/locked", "locked"},
		{"none", "worktrees/none", "no change"}, {"open", "worktrees/open", "open"},
		{"unpushed", "worktrees/unpushed", "ahead"}}
	if !reflect.DeepEqual(kept, wantKept) {
		t.Errorf("Tidy keeps %+v; want %+v", kept, wantKept)
	}
	a, err := plan.Accept(ctx, p)
	if r := plan.Apply(ctx, p, a); err != nil || r.Err != nil {
		t.Fatalf("the sweep gave %v, %v", err, r.Err)
	}
	if len(g.Trees) != 7 || g.Heads["main"] != "m2" || g.Heads["merged"] != "" || g.Heads["dirty"] != "c4" {
		t.Errorf("after the sweep, git holds %+v and %+v", g.Trees, g.Heads)
	}
}

func TestTidyJudgesABranchByWhatItsChangesHoldAndNotByWhatTheFetchPrunes(t *testing.T) {
	d, g, c := world()
	// stacked's commit is held in git by the remote-tracking branch of another work, which the plan's fetch prunes,
	// as GitHub deletes a branch once its change merges. Its own change's head comes from it.
	g.Trees = append(g.Trees, ports.Worktree{Path: "/r/worktrees/stacked", Head: "c12", Branch: "stacked"})
	g.Heads["stacked"] = "c12"
	c.Put("o/r", "stacked", 12, "merged", "c12y")
	c.Comes["c12y"] = []string{"c12"}
	g.Tracking["origin/stacked-on"] = "c12"
	g.Fetched = func(g *fake.Git) {
		delete(g.Tracking, "origin/stacked-on")
		g.Tracking["origin/main"] = "m3"
	}
	p, kept, err := Tidy(ctx, d)
	if err != nil || !slices.Contains(does(p), "delete the branch stacked, at c12, whose change #12 merged") ||
		slices.ContainsFunc(kept, func(k Kept) bool { return k.Branch == "stacked" }) {
		t.Fatalf("Tidy plans %q, keeps %+v, %v; want stacked swept", does(p), kept, err)
	}
	a, err := plan.Accept(ctx, p)
	if r := plan.Apply(ctx, p, a); err != nil || r.Err != nil || g.Heads["stacked"] != "" || g.Heads["main"] != "m3" {
		t.Errorf("the sweep gave %v, %v, leaving stacked at %q and main at %q", err, r.Err, g.Heads["stacked"],
			g.Heads["main"])
	}
}

func TestTidyKeepsThePersonsCheckoutAndWhereKitRuns(t *testing.T) {
	d, g, _ := world()
	g.RootDir = "/r/worktrees/merged"
	g.Trees[0].Branch = "closed"
	g.Trees = append(g.Trees[:2], g.Trees[3:]...)
	_, kept, err := Tidy(ctx, d)
	if err != nil || kept[0] != (Kept{"closed", "/r", "your checkout"}) || kept[4] != (Kept{"merged", "worktrees/merged", "here"}) {
		t.Errorf("Tidy keeps %+v, %v; want the person's own checkout and the tree kit runs in", kept, err)
	}
}

func TestTidyBringsTheDefaultBranchUpToDateWhereverItIs(t *testing.T) {
	d, g, _ := world()
	g.Trees[0].Branch = ""
	p, _, _ := Tidy(ctx, d)
	if last := p.Operations[len(p.Operations)-1].Step(); last.Command != "git fetch . refs/remotes/origin/main:refs/heads/main" {
		t.Errorf("with main out in no tree, Tidy's last step is %+v", last)
	}
	delete(g.Heads, "main")
	p, _, _ = Tidy(ctx, d)
	if last := p.Operations[len(p.Operations)-1].Step(); strings.HasPrefix(last.Does, "bring main") {
		t.Error("with no branch main, Tidy brings it up to date")
	}
}

func TestTidyAsksGitHubOfTheRepositoryOriginFetchesFrom(t *testing.T) {
	for _, address := range []string{"git@github.com:o/r.git", "git@github.com:o/r", "https://github.com/o/r.git",
		"https://github.com/o/r", "https://github.com/o/r/", "https://x-access-token@github.com/o/r.git",
		"ssh://git@github.com/o/r.git"} {
		if found := github.FindStringSubmatch(address); found == nil || found[1] != "o/r" {
			t.Errorf("%s gives %q; want o/r", address, found)
		}
	}
	for _, address := range []string{"https://gitlab.com/o/r.git", "/r/origin.git", "https://github.com/o/r/x", "https://github.com/o"} {
		if found := github.FindStringSubmatch(address); found != nil {
			t.Errorf("%s gives %q; want no repository of GitHub's", address, found)
		}
	}
	d, g, _ := world()
	g.Remotes["origin"] = "/r/origin.git"
	if _, _, err := Tidy(ctx, d); err == nil || !strings.Contains(err.Error(), "origin fetches from /r/origin.git") {
		t.Errorf("Tidy where origin is not GitHub gave %v", err)
	}
	// An address of https can hold a token, which kit does not say, even where no parser of addresses takes it.
	g.Remotes["origin"] = "https://x-access-token:ghp_secret@gitlab.com/o/r.git"
	if _, _, err := Tidy(ctx, d); err == nil || strings.Contains(err.Error(), "secret") ||
		!strings.Contains(err.Error(), "https://gitlab.com/o/r.git") {
		t.Errorf("Tidy where origin holds a token gave %v", err)
	}
	for address, want := range map[string]string{
		"https://u:p%zz/#?@gitlab.com/o/r.git": "https://gitlab.com/o/r.git",
		"https://gitlab.com/o/r.git?token=s":   "https://gitlab.com/o/r.git",
		"https://gitlab.com/o/r.git#s":         "https://gitlab.com/o/r.git",
		"git@gitlab.com:o/r.git":               "git@gitlab.com:o/r.git",
		"/r/origin.git":                        "/r/origin.git",
	} {
		if got := redacted(address); got != want {
			t.Errorf("redacted(%q) = %q; want %q", address, got, want)
		}
	}
}

func TestTidySaysWhyItCannotPlan(t *testing.T) {
	for name, broken := range map[string]func(*fake.Git, *fake.Changes){
		"root":     func(g *fake.Git, _ *fake.Changes) { g.Err = errors.New("broken") },
		"trees":    func(g *fake.Git, _ *fake.Changes) { g.Fails["worktrees"] = errors.New("broken") },
		"remote":   func(g *fake.Git, _ *fake.Changes) { delete(g.Remotes, "origin") },
		"default":  func(g *fake.Git, _ *fake.Changes) { delete(g.Defaults, "origin") },
		"branches": func(g *fake.Git, _ *fake.Changes) { g.Fails["branches"] = errors.New("broken") },
		"changes":  func(_ *fake.Git, c *fake.Changes) { c.Err = errors.New("broken") },
		"status":   func(g *fake.Git, _ *fake.Changes) { g.Fails["status /r/worktrees/merged"] = errors.New("broken") },
		"ignored":  func(g *fake.Git, _ *fake.Changes) { g.Fails["ignored /r/worktrees/merged"] = errors.New("broken") },
		"holds":    func(_ *fake.Git, c *fake.Changes) { c.Holding = errors.New("broken") },
	} {
		d, g, c := world()
		broken(g, c)
		if _, _, err := Tidy(ctx, d); err == nil {
			t.Errorf("Tidy with %s broken gave no error", name)
		}
	}
}
