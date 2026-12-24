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
