package git

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/ports"
)

var ctx = context.Background()

// answering gives processes that answer each run of git with what said gives for its arguments.
func answering(said func(args []string) (string, int, error)) *fake.Processes {
	return &fake.Processes{Answer: func(c ports.Cmd) (int, error) {
		out, code, err := said(c.Args)
		io.WriteString(c.Stdout, out)
		io.WriteString(c.Stderr, "fatal: what git said\n")
		return code, err
	}}
}

// clone makes, in a folder of the test's own, what git keeps of a clone at r, and of a worktree of it at r/wt x,
// and gives the folder, with no link in its path.
func clone(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		"r/.git/HEAD":                       "ref: refs/heads/main\n",
		"r/.git/worktrees/wt/commondir":     "../..\n",
		"r/wt x/.git":                       "gitdir: " + dir + "/r/.git/worktrees/wt\n",
		"sub/.git":                          "gitdir: ../r/.git/modules/sub\n",
		"r/.git/modules/sub/HEAD":           "ref: refs/heads/main\n",
		"odd/.git":                          "not git's words\n",
		"lost/.git":                         "gitdir: " + dir + "/gone\n",
		"r/.git/worktrees/astray/commondir": "../../../nowhere\n",
		"astray/.git":                       "gitdir: " + dir + "/r/.git/worktrees/astray\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRootGivesTheWorkingTreeAndTheCommonDirectory(t *testing.T) {
	dir := clone(t)
	p := answering(func([]string) (string, int, error) { return dir + "/r/wt x\ninternal/\n", 0, nil })
	root, below, common, err := New(p).Root(ctx, dir+"/r/wt x/internal")
	if root != dir+"/r/wt x" || below != "internal" || common != dir+"/r/.git" || err != nil {
		t.Errorf("Root = %s, %s, %s, %v; want the worktree, internal, and the clone's .git", root, below, common, err)
	}
	want := []string{"-C", dir + "/r/wt x/internal", "rev-parse", "--show-toplevel", "--show-prefix"}
	if p.Runs[0].Path != "git" || !reflect.DeepEqual(p.Runs[0].Args, want) {
		t.Errorf("Root ran %s %q; want git %q", p.Runs[0].Path, p.Runs[0].Args, want)
	}
}

func TestCommonReadsWhatGitKeepsAndStartsNoGit(t *testing.T) {
	dir := clone(t)
	p := &fake.Processes{}
	g := New(p)
	// A link to the clone is read through: the common directory has no link in its path, as git gives it.
	if err := os.Symlink(dir+"/r", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	for root, want := range map[string]string{
		dir + "/r":      dir + "/r/.git",
		dir + "/link":   dir + "/r/.git",
		dir + "/r/wt x": dir + "/r/.git",
		dir + "/sub":    dir + "/r/.git/modules/sub",
	} {
		if common, err := g.Common(root); common != want || err != nil {
			t.Errorf("Common(%s) = %q, %v; want %s", root, common, err, want)
		}
	}
	for root, said := range map[string]string{
		dir + "/none":   "is the root of no working tree",
		dir + "/odd":    "does not name the worktree's directory",
		dir + "/lost":   "git: ",
		dir + "/astray": "git: ",
	} {
		if _, err := g.Common(root); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("Common(%s) gave %v; want an error that says %q", root, err, said)
		}
	}
	if len(p.Runs) != 0 {
		t.Errorf("Common ran %d programs; want none", len(p.Runs))
	}
}

func TestRootSaysWhatGitSaidWhereItIsNoClone(t *testing.T) {
	for _, p := range []*fake.Processes{
		answering(func([]string) (string, int, error) { return "", 128, nil }),
		answering(func([]string) (string, int, error) { return "", -1, errors.New("git: not found") }),
		answering(func([]string) (string, int, error) { return "/a\nroot\nwith a line's end\n", 0, nil }),
		answering(func([]string) (string, int, error) { return "/r\n", 0, nil }),
		answering(func([]string) (string, int, error) { return "\n\n", 0, nil }),
		answering(func([]string) (string, int, error) { return "/r\nno end", 0, nil }),
		answering(func([]string) (string, int, error) { return "/no/clone/here\n\n", 0, nil }),
	} {
		if _, _, _, err := New(p).Root(ctx, "/tmp"); err == nil || !strings.HasPrefix(err.Error(), "git: ") {
			t.Errorf("Root gave the error %v; want one that begins git:", err)
		}
	}
}

func TestTrackedSaysWhetherGitTracksAPath(t *testing.T) {
	p := answering(func(args []string) (string, int, error) {
		if args[len(args)-1] == ".kit/env" {
			return ".kit/env\n", 0, nil
		}
		return "", 1, nil
	})
	g := New(p)
	if yes, err := g.Tracked(ctx, "/r", ".kit/env"); !yes || err != nil {
		t.Errorf("Tracked(.kit/env) = %v, %v; want true", yes, err)
	}
	if yes, err := g.Tracked(ctx, "/r", ".kit/bin/x"); yes || err != nil {
		t.Errorf("Tracked(.kit/bin/x) = %v, %v; want false", yes, err)
	}
	want := []string{"-C", "/r", "ls-files", "--error-unmatch", "--", ".kit/bin/x"}
	if !reflect.DeepEqual(p.Runs[1].Args, want) {
		t.Errorf("Tracked ran git %q; want git %q", p.Runs[1].Args, want)
	}
	bad := New(answering(func([]string) (string, int, error) { return "", 128, nil }))
	if _, err := bad.Tracked(ctx, "/tmp", "x"); err == nil || !strings.Contains(err.Error(), "what git said") {
		t.Errorf("Tracked gave the error %v; want what git said", err)
	}
}

// script gives processes that answer git by its subcommand, the word after -C <dir>: each answer is what git
// prints, and its status. A subcommand with no answer fails as git does, with status 128.
func script(answers map[string]struct {
	out  string
	code int
}) *fake.Processes {
	return &fake.Processes{Answer: func(c ports.Cmd) (int, error) {
		a, ok := answers[strings.Join(c.Args[2:], " ")]
		if !ok {
			io.WriteString(c.Stderr, "fatal: not scripted\n")
			return 128, nil
		}
		io.WriteString(c.Stdout, a.out)
		return a.code, nil
	}}
}

type answer = struct {
	out  string
	code int
}

func TestWorktreesReadsGitsListOfTheTrees(t *testing.T) {
	list := "worktree /r\x00HEAD aaa\x00branch refs/heads/main\x00\x00" +
		"worktree /r/w t\x00HEAD bbb\x00branch refs/heads/4/x\x00locked\x00\x00" +
		"worktree /gone\x00HEAD ccc\x00detached\x00prunable gitdir file points to non-existent location\x00\x00"
	g := New(script(map[string]answer{"worktree list --porcelain -z": {list, 0}}))
	got, err := g.Worktrees(ctx, "/r")
	want := []ports.Worktree{
		{Path: "/r", Head: "aaa", Branch: "main", Main: true},
		{Path: "/r/w t", Head: "bbb", Branch: "4/x", Locked: true},
		{Path: "/gone", Head: "ccc", Gone: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Worktrees = %+v, %v; want %+v", got, err, want)
	}
	if _, err := New(script(nil)).Worktrees(ctx, "/r"); err == nil || !strings.Contains(err.Error(), "git worktree: fatal: not scripted") {
		t.Errorf("Worktrees where git fails gave %v; want what git said", err)
	}
	// A line before any tree is no tree's.
	if got, _ := New(script(map[string]answer{"worktree list --porcelain -z": {"HEAD x\x00", 0}})).Worktrees(ctx, "/r"); len(got) != 0 {
		t.Errorf("Worktrees of a line with no tree = %+v; want none", got)
	}
}

func TestBranchesReadsEachBranchAndItsCommit(t *testing.T) {
	g := New(script(map[string]answer{"for-each-ref --format=%(refname:strip=2)%00%(objectname) refs/heads/": {"4/x\x00bbb\nmain\x00aaa\n", 0}}))
	got, err := g.Branches(ctx, "/r")
	if want := []ports.Branch{{Name: "4/x", Tip: "bbb"}, {Name: "main", Tip: "aaa"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Branches = %+v, %v; want %+v", got, err, want)
	}
	if got, err := New(script(nil)).Branches(ctx, "/r"); got != nil || err == nil {
		t.Errorf("Branches where git fails = %+v, %v; want an error", got, err)
	}
}

func TestDirtyIgnoredAndHeldAskGitWhatItSees(t *testing.T) {
	g := New(script(map[string]answer{
		"ls-files --others --ignored --exclude-standard -z": {".env\x00.kit/bin/x\x00", 0},
		"status --porcelain -z --untracked-files=all":       {"?? new\x00", 0},
		"rev-list -n 1 aaa --not --remotes":                 {"", 0},
		"rev-list -n 1 bbb --not --remotes":                 {"bbb\n", 0},
	}))
	if dirty, err := g.Dirty(ctx, "/r"); !dirty || err != nil {
		t.Errorf("Dirty with a file git does not track = %v, %v; want true", dirty, err)
	}
	if held, err := g.Held(ctx, "/r", "aaa"); !held || err != nil {
		t.Errorf("Held of a commit a remote holds = %v, %v; want true", held, err)
	}
	if held, err := g.Held(ctx, "/r", "bbb"); held || err != nil {
		t.Errorf("Held of a commit of the branch's own = %v, %v; want false", held, err)
	}
	if held, err := g.Held(ctx, "/r", "ccc"); held || err == nil {
		t.Errorf("Held of a commit git does not know = %v, %v; want an error", held, err)
	}
	if files, err := g.Ignored(ctx, "/r"); !reflect.DeepEqual(files, []string{".env", ".kit/bin/x"}) || err != nil {
		t.Errorf("Ignored = %q, %v", files, err)
	}
	clean := New(script(map[string]answer{"status --porcelain -z --untracked-files=all": {"", 0},
		"ls-files --others --ignored --exclude-standard -z": {"", 0}}))
	if files, err := clean.Ignored(ctx, "/r"); files == nil || len(files) != 0 || err != nil {
		t.Errorf("Ignored of a tree with none = %q, %v; want none, and not nil", files, err)
	}
	if dirty, err := clean.Dirty(ctx, "/r"); dirty || err != nil {
		t.Errorf("Dirty of a clean tree = %v, %v; want false", dirty, err)
	}
}

func TestRemoteAndDefaultSayWhatGitKeeps(t *testing.T) {
	g := New(script(map[string]answer{
		"config --get remote.origin.url":                {"git@github.com:o/r.git\n", 0},
		"symbolic-ref --short refs/remotes/origin/HEAD": {"origin/main\n", 0},
	}))
	if url, err := g.Remote(ctx, "/r", "origin"); url != "git@github.com:o/r.git" || err != nil {
		t.Errorf("Remote = %q, %v", url, err)
	}
	if branch, err := g.Default(ctx, "/r", "origin"); branch != "main" || err != nil {
		t.Errorf("Default = %q, %v; want main", branch, err)
	}
	if _, err := New(script(nil)).Remote(ctx, "/r", "up"); err == nil || err.Error() != "git: the clone has no remote up" {
		t.Errorf("Remote of a remote there is none of gave %v", err)
	}
	if _, err := New(script(nil)).Default(ctx, "/r", "up"); err == nil || !strings.Contains(err.Error(), "git remote set-head up --auto") {
		t.Errorf("Default where git keeps none gave %v; want the command that sets it", err)
	}
}

func TestTheActsRunGitAndSayWhatItSaid(t *testing.T) {
	ok := map[string]answer{
		"fetch --prune --quiet origin":            {"", 0},
		"worktree remove /r/w":                    {"", 0},
		"worktree prune":                          {"", 0},
		"rev-parse --verify --quiet refs/heads/x": {"bbb\n", 0},
		"branch --delete --force x":               {"", 0},
	}
	p := script(ok)
	g := New(p)
	for _, err := range []error{g.Fetch(ctx, "/r", "origin"), g.RemoveWorktree(ctx, "/r", "/r/w"),
		g.PruneWorktrees(ctx, "/r"), g.DeleteBranch(ctx, "/r", "x", "bbb")} {
		if err != nil {
			t.Errorf("an act gave %v", err)
		}
	}
	if len(p.Runs) != 5 || p.Runs[0].Args[0] != "-C" || p.Runs[0].Args[1] != "/r" {
		t.Errorf("the acts ran %+v", p.Runs)
	}
	if err := g.DeleteBranch(ctx, "/r", "x", "aaa"); err == nil || !strings.Contains(err.Error(), "points to bbb now, not to aaa") {
		t.Errorf("DeleteBranch of a branch that moved gave %v", err)
	}
	failing := New(script(nil))
	for _, err := range []error{failing.Fetch(ctx, "/r", "origin"), failing.RemoveWorktree(ctx, "/r", "/r/w"),
		failing.PruneWorktrees(ctx, "/r"), failing.DeleteBranch(ctx, "/r", "x", "bbb")} {
		if err == nil || !strings.HasPrefix(err.Error(), "git ") {
			t.Errorf("an act where git fails gave %v; want what git said", err)
		}
	}
	broken := New(answering(func([]string) (string, int, error) { return "", -1, errors.New("no git") }))
	if err := broken.Fetch(ctx, "/r", "origin"); err == nil || err.Error() != "git: no git" {
		t.Errorf("Fetch with no git gave %v", err)
	}
}

func TestFastForwardMergesWhereTheBranchIsOutAndFetchesElsewhere(t *testing.T) {
	p := script(map[string]answer{
		"symbolic-ref --quiet --short HEAD":                {"main\n", 0},
		"merge --ff-only --quiet refs/remotes/origin/main": {"", 0},
	})
	if err := New(p).FastForward(ctx, "/r", "main", "origin/main"); err != nil || len(p.Runs) != 2 {
		t.Errorf("FastForward where main is out gave %v, after %+v", err, p.Runs)
	}
	p = script(map[string]answer{
		"symbolic-ref --quiet --short HEAD":                        {"", 1},
		"fetch --quiet . refs/remotes/origin/main:refs/heads/main": {"", 0},
	})
	if err := New(p).FastForward(ctx, "/r", "main", "origin/main"); err != nil || len(p.Runs) != 2 {
		t.Errorf("FastForward where main is not out gave %v, after %+v", err, p.Runs)
	}
	broken := New(answering(func([]string) (string, int, error) { return "", -1, errors.New("no git") }))
	if err := broken.FastForward(ctx, "/r", "main", "origin/main"); err == nil {
		t.Error("FastForward with no git gave no error")
	}
}
