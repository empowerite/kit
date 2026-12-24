//go:build nightly

package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/ports"
)

// machine runs real programs, as the os adapter does; a test of this package may not import that one.
type machine struct{}

func (machine) Run(ctx context.Context, c ports.Cmd) (int, error) {
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Stdout, cmd.Stderr = c.Stdout, c.Stderr
	var ended *exec.ExitError
	if err := cmd.Run(); errors.As(err, &ended) {
		return ended.ExitCode(), nil
	} else if err != nil {
		return -1, err
	}
	return 0, nil
}

func (machine) Replace(ports.Cmd) error { return errors.New("not here") }

func TestGitFindsTheRootAndWhatItTracksForReal(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "worktree", "add", "-q", "--orphan", "-b", "w", dir + "/wt"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(dir+"/tracked", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "tracked").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	g := New(machine{})
	root, below, common, err := g.Root(ctx, dir+"/wt")
	if root != dir+"/wt" || below != "" || common != dir+"/.git" || err != nil {
		t.Errorf("Root = %s, %s, %s, %v; want the worktree and the clone's .git", root, below, common, err)
	}
	// However the folder is spelled, git gives it by its path from the root.
	if err := os.MkdirAll(dir+"/wt/Sub/Deeper", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"/wt/Sub", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	if _, below, _, err := g.Root(ctx, dir+"/link/Deeper"); below != "Sub/Deeper" || err != nil {
		t.Errorf("Root through a link gave %q, %v; want Sub/Deeper", below, err)
	}
	if yes, err := g.Tracked(ctx, dir, "tracked"); !yes || err != nil {
		t.Errorf("Tracked(tracked) = %v, %v; want true", yes, err)
	}
	if yes, err := g.Tracked(ctx, dir, "other"); yes || err != nil {
		t.Errorf("Tracked(other) = %v, %v; want false", yes, err)
	}
	// What kit reads of the files git keeps is what git itself says.
	for _, root := range []string{dir, dir + "/wt"} {
		out, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
		if common, _ := g.Common(root); err != nil || common != strings.TrimSpace(string(out)) {
			t.Errorf("Common(%s) = %s; git says %s (%v)", root, common, out, err)
		}
	}
	if _, _, _, err := g.Root(ctx, "/"); err == nil {
		t.Error("Root of / gave no error")
	}
}

// run runs real git in dir, as a person with a name and no key, and gives what it printed.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	all := append([]string{"-C", dir, "-c", "user.name=kit", "-c", "user.email=kit@example.com", "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.Command("git", all...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestTheWorksActsForReal(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	run(t, dir, "init", "-q", "--bare", "-b", "main", "origin.git")
	run(t, dir, "clone", "-q", dir+"/origin.git", "c")
	c := dir + "/c"
	run(t, c, "commit", "-q", "--allow-empty", "-m", "one")
	run(t, c, "push", "-q", "origin", "main")
	run(t, c, "remote", "set-head", "origin", "--auto")
	run(t, c, "worktree", "add", "-q", "-b", "pushed", dir+"/w pushed")
	run(t, dir+"/w pushed", "commit", "-q", "--allow-empty", "-m", "pushed")
	run(t, dir+"/w pushed", "push", "-q", "origin", "pushed")
	run(t, c, "worktree", "add", "-q", "-b", "own", dir+"/w own")
	run(t, dir+"/w own", "commit", "-q", "--allow-empty", "-m", "own")
	if err := os.WriteFile(dir+"/w own/new", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, c, "worktree", "add", "-q", "-b", "gone", dir+"/w gone")
	if err := os.RemoveAll(dir + "/w gone"); err != nil {
		t.Fatal(err)
	}
	g := New(machine{})

	trees, err := g.Worktrees(ctx, c)
	by := map[string]ports.Worktree{}
	for _, tree := range trees {
		by[tree.Branch] = tree
	}
	if err != nil || len(trees) != 4 || !trees[0].Main || trees[0].Path != c || by["pushed"].Path != dir+"/w pushed" ||
		!by["gone"].Gone || by["pushed"].Gone || by["pushed"].Main {
		t.Fatalf("Worktrees = %+v, %v", trees, err)
	}
	branches, err := g.Branches(ctx, c)
	tips := map[string]string{}
	for _, b := range branches {
		tips[b.Name] = b.Tip
	}
	if err != nil || len(tips) != 4 || tips["pushed"] != run(t, c, "rev-parse", "pushed") {
		t.Fatalf("Branches = %+v, %v", branches, err)
	}
	if dirty, err := g.Dirty(ctx, dir+"/w own"); !dirty || err != nil {
		t.Errorf("Dirty of a tree with a new file = %v, %v; want true", dirty, err)
	}
	run(t, dir+"/w own", "config", "core.excludesFile", dir+"/excludes")
	if err := os.WriteFile(dir+"/excludes", []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/w own/.env", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if files, err := g.Ignored(ctx, dir+"/w own"); len(files) != 1 || files[0] != ".env" || err != nil {
		t.Errorf("Ignored = %q, %v; want .env", files, err)
	}
	if dirty, err := g.Dirty(ctx, dir+"/w pushed"); dirty || err != nil {
		t.Errorf("Dirty of a clean tree = %v, %v; want false", dirty, err)
	}
	if held, err := g.Held(ctx, c, tips["pushed"]); !held || err != nil {
		t.Errorf("Held of a pushed commit = %v, %v; want true", held, err)
	}
	if held, err := g.Held(ctx, c, tips["own"]); held || err != nil {
		t.Errorf("Held of a commit of the branch's own = %v, %v; want false", held, err)
	}
	if url, err := g.Remote(ctx, c, "origin"); url != dir+"/origin.git" || err != nil {
		t.Errorf("Remote = %q, %v", url, err)
	}
	if branch, err := g.Default(ctx, c, "origin"); branch != "main" || err != nil {
		t.Errorf("Default = %q, %v; want main", branch, err)
	}

	// git refuses to remove a tree it sees a change in, and to delete a branch that moved or that a tree has out.
	if err := g.RemoveWorktree(ctx, c, dir+"/w own"); err == nil {
		t.Error("RemoveWorktree of a dirty tree gave no error")
	}
	if err := g.DeleteBranch(ctx, c, "pushed", tips["own"]); err == nil {
		t.Error("DeleteBranch of a branch that points elsewhere gave no error")
	}
	if err := g.DeleteBranch(ctx, c, "pushed", tips["pushed"]); err == nil {
		t.Error("DeleteBranch of a branch a tree has out gave no error")
	}
	for _, err := range []error{g.RemoveWorktree(ctx, c, dir+"/w pushed"), g.PruneWorktrees(ctx, c),
		g.DeleteBranch(ctx, c, "pushed", tips["pushed"]), g.DeleteBranch(ctx, c, "gone", tips["gone"])} {
		if err != nil {
			t.Errorf("an act gave %v", err)
		}
	}
	if trees, _ := g.Worktrees(ctx, c); len(trees) != 2 {
		t.Errorf("after the acts, Worktrees = %+v; want the checkout and the dirty tree", trees)
	}

	// The remote moves on, and its branch pushed is gone: a fetch prunes it, and main moves forward.
	run(t, dir, "clone", "-q", dir+"/origin.git", "other")
	run(t, dir+"/other", "commit", "-q", "--allow-empty", "-m", "two")
	run(t, dir+"/other", "push", "-q", "origin", "main", ":pushed")
	if err := g.Fetch(ctx, c, "origin"); err != nil {
		t.Fatal(err)
	}
	if held, _ := g.Held(ctx, c, tips["pushed"]); held {
		t.Error("after a fetch, a commit only a pruned branch held is still held")
	}
	if err := g.FastForward(ctx, c, "main", "origin/main"); err != nil || run(t, c, "rev-parse", "main") != run(t, c, "rev-parse", "origin/main") {
		t.Errorf("FastForward where main is out gave %v", err)
	}
	run(t, c, "switch", "-q", "--detach")
	run(t, dir+"/other", "commit", "-q", "--allow-empty", "-m", "three")
	run(t, dir+"/other", "push", "-q", "origin", "main")
	g.Fetch(ctx, c, "origin")
	if err := g.FastForward(ctx, c, "main", "origin/main"); err != nil || run(t, c, "rev-parse", "main") != run(t, c, "rev-parse", "origin/main") {
		t.Errorf("FastForward where main is not out gave %v", err)
	}
	// A branch with commits of its own does not move to where it would take a merge.
	run(t, c, "branch", "-f", "main", tips["own"])
	if err := g.FastForward(ctx, c, "main", "origin/main"); err == nil {
		t.Error("FastForward of a branch with commits of its own gave no error")
	}
}
