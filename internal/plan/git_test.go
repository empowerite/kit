package plan

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/ports"
)

// clone gives a fake git with a checkout of main at /r, a tree at /r/w with the branch w out, at b, which the remote
// holds, and a record of a tree at /gone, whose folder is gone.
func clone() *fake.Git {
	return &fake.Git{RootDir: "/r",
		Trees: []ports.Worktree{{Path: "/r", Head: "a", Branch: "main", Main: true}, {Path: "/r/w", Head: "b", Branch: "w"},
			{Path: "/gone", Head: "g", Branch: "g", Gone: true}},
		Heads: map[string]string{"main": "a", "w": "b", "g": "g"}, Dirt: map[string]bool{}, Kept: map[string]bool{"b": true},
		Tracking: map[string]string{"origin/main": "c"}, Fails: map[string]error{}}
}

func sweep(g *fake.Git) Plan {
	tree := g.Trees[1]
	return Plan{Act: "tidy", Operations: []Operation{
		Fetch(g, "/r", "origin"),
		PruneWorktrees(g, "/r"),
		RemoveWorktree(g, fake.NewFiles(), "/r", tree, "w", "whose change #1 merged"),
		DeleteBranch(g, "/r", "w", "b", nil, "whose change #1 merged"),
		DeleteBranch(g, "/r", "g", "g", []string{"g"}, "whose change #2 closed"),
		FastForward(g, "/r", "main", "origin/main", true),
	}}
}

func TestASweepIsApprovedByItsPlanAloneAndLosesNothing(t *testing.T) {
	g := clone()
	p := sweep(g)
	a, err := Accept(ctx, p)
	if err != nil || a.Proof.Kind != "plan" || a.Hash != hash(t, p) {
		t.Fatalf("Accept = %+v, %v; want the plan's hash, approved by the plan", a, err)
	}
	r := Apply(ctx, p, a)
	want := []string{"fetch origin", "prune", "remove /r/w", "delete w", "delete g", "forward /r main origin/main"}
	if r.Err != nil || len(r.Done) != 6 || !reflect.DeepEqual(g.Did, want) {
		t.Errorf("Apply did %q, %v", g.Did, r.Err)
	}
	var out bytes.Buffer
	PrintResult(&out, r)
	undo := "To undo what was done:\n  git branch g g\n  git branch w b\n  git worktree add /r/w w\n"
	if !strings.HasSuffix(out.String(), undo) {
		t.Errorf("PrintResult gave %q; want it to end in the commands that undo, the last first:\n%s", out.String(), undo)
	}
	steps := p.steps()
	if steps[0].Command != "git fetch --prune origin" || steps[3].Does != "delete the branch w, at b, whose change #1 merged" ||
		steps[5].Command != "git -C /r merge --ff-only origin/main" || steps[2].Undo != "git worktree add /r/w w" {
		t.Errorf("the steps are %+v", steps)
	}
	if c := FastForward(g, "/r", "main", "origin/main", false).Step().Command; c != "git fetch . refs/remotes/origin/main:refs/heads/main" {
		t.Errorf("FastForward of a branch no tree has out says %q", c)
	}
}

func TestAPlanThatCanLoseWorkIsNotAcceptedAlone(t *testing.T) {
	files, _ := world()
	p := Plan{Act: "tools add", Operations: []Operation{Fetch(clone(), "/r", "origin"), WriteFile(files, "/r", "kit.yml", nil)}}
	if _, err := Accept(ctx, p); err == nil || !strings.Contains(err.Error(), "can lose work (write kit.yml)") {
		t.Errorf("Accept of a plan that writes a file gave %v", err)
	}
	g := clone()
	g.Fails["worktrees"] = errors.New("broken")
	if _, err := Accept(ctx, sweep(g)); err == nil {
		t.Error("Accept of a plan whose facts cannot be read gave no error")
	}
}

func TestTheFactsOfASweepAreWhatItActsOn(t *testing.T) {
	g := clone()
	p := sweep(g)
	before := hash(t, p)
	for _, change := range []func(){
		func() { g.Dirt["/r/w"] = true },
		func() { g.Trees[1].Head = "b2" },
		func() { g.Heads["w"] = "b2" },
		func() { g.Heads["main"] = "a2" },
		func() { g.Trees[2].Gone = false },
		func() { g.Ignores = map[string][]string{"/r/w": {".env"}} },
	} {
		change()
		if after := hash(t, p); after == before {
			t.Error("a change to what the sweep acts on left its hash as it was")
		}
		before = hash(t, p)
	}
	g.Trees = g.Trees[:1]
	delete(g.Heads, "w")
	delete(g.Heads, "main")
	for _, o := range []Operation{p.Operations[2], p.Operations[3], p.Operations[5]} {
		if facts, err := o.Facts(ctx); facts != "absent" || err != nil {
			t.Errorf("%s: facts of what is gone = %q, %v; want absent", o.Step().Does, facts, err)
		}
	}
	g.Trees = clone().Trees
	for _, read := range []string{"ignored /r/w", "status /r/w"} {
		g.Fails[read] = errors.New("broken")
		if _, err := p.Operations[2].Facts(ctx); err == nil {
			t.Errorf("the facts of a removal where git fails at %s gave no error", read)
		}
	}
	g.Fails["worktrees"] = errors.New("broken")
	if _, err := p.Operations[2].Facts(ctx); err == nil {
		t.Error("the facts of a removal where git cannot list the trees gave no error")
	}
}

func TestABranchIsDeletedOnlyWhileARemoteHoldsItsCommit(t *testing.T) {
	g := clone()
	// The fetch prunes the remote-tracking branch that held w's commit, and no change of w holds it.
	g.Fetched = func(g *fake.Git) { delete(g.Kept, "b") }
	g.Trees = g.Trees[:1]
	p := Plan{Act: "tidy", Operations: []Operation{Fetch(g, "/r", "origin"), DeleteBranch(g, "/r", "w", "b", []string{"x"}, "")}}
	a, _ := Accept(ctx, p)
	r := Apply(ctx, p, a)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "kit keeps the branch w: no remote holds its commit b") || g.Heads["w"] != "b" {
		t.Errorf("Apply gave %v, leaving w at %q; want w kept", r.Err, g.Heads["w"])
	}
	g.Fails["held b"] = errors.New("broken")
	if err := DeleteBranch(g, "/r", "w", "b", nil, "").Apply(ctx); err == nil || err.Error() != "broken" {
		t.Errorf("a deletion where git cannot say what the remote holds gave %v", err)
	}
}

func TestACommandQuotesAPathAShellWouldTakeApart(t *testing.T) {
	for path, want := range map[string]string{"/r/w-1.x_y": "/r/w-1.x_y", "/r/w x": "'/r/w x'", "/r/it's": `'/r/it'\''s'`, "": "''",
		"a;$(rm -rf ~)`x`": "'a;$(rm -rf ~)`x`'", "origin/main": "origin/main"} {
		if got := quoted(path); got != want {
			t.Errorf("quoted(%q) = %s; want %s", path, got, want)
		}
	}
	tree := ports.Worktree{Path: "/r/w x", Branch: "w"}
	if s := RemoveWorktree(clone(), fake.NewFiles(), "/r", tree, "w x", "").Step(); s.Command != "git worktree remove '/r/w x'" || s.Undo != "git worktree add '/r/w x' w" {
		t.Errorf("the step of a tree whose path holds a space is %+v", s)
	}
	// git allows a branch's name that a shell would run.
	odd := "x;$(touch y)"
	if s := DeleteBranch(clone(), "/r", odd, "b", nil, "").Step(); s.Command != "git branch --delete --force 'x;$(touch y)'" ||
		s.Undo != "git branch 'x;$(touch y)' b" {
		t.Errorf("the step of a branch whose name a shell would run is %+v", s)
	}
	if s := FastForward(clone(), "/r", odd, "origin/"+odd, false).Step(); s.Command != "git fetch . 'refs/remotes/origin/x;$(touch y):refs/heads/x;$(touch y)'" {
		t.Errorf("the fast-forward of a branch whose name a shell would run is %+v", s)
	}
}

func TestATreeIsRemovedOnlyWhileItHoldsNoIgnoredFileKitDidNotPlace(t *testing.T) {
	g := clone()
	files := fake.NewFiles()
	files.Write("/r/w/.kit/.gitignore", []byte("/.gitignore\n/bin/x\n"), 0o444)
	g.Ignores = map[string][]string{"/r/w": {".kit/.gitignore", ".kit/bin/x"}}
	if unplaced, err := Unplaced(ctx, files, g, "/r/w"); len(unplaced) != 0 || err != nil {
		t.Errorf("Unplaced of a tree that holds what kit placed alone = %q, %v; want none", unplaced, err)
	}
	// A file appears in the tree after the plan was made: the removal asks again, and keeps the tree.
	op := RemoveWorktree(g, files, "/r", g.Trees[1], "w", "")
	g.Ignores["/r/w"] = append(g.Ignores["/r/w"], ".kit/mine", ".env")
	if err := op.Apply(ctx); err == nil || !strings.Contains(err.Error(), "kit keeps the worktree w: it holds files git ignores that kit did not place, such as .kit/mine") || len(g.Trees) != 3 {
		t.Errorf("the removal of a tree with an ignored file of its own gave %v", err)
	}
	g.Fails["ignored /r/w"] = errors.New("broken")
	if err := op.Apply(ctx); err == nil {
		t.Error("the removal where git cannot say what it ignores gave no error")
	}
	delete(g.Fails, "ignored /r/w")
	files.Fail["read /r/w/.kit/.gitignore"] = errors.New("unreadable")
	if _, err := Unplaced(ctx, files, g, "/r/w"); err == nil {
		t.Error("Unplaced where .kit/.gitignore cannot be read gave no error")
	}
}
