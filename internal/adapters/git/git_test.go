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
