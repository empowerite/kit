//go:build nightly

package main

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/cli"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/toolchain"
	"github.com/empowerite/kit/internal/works"
)

// TestShellcheckPinnedFetchedAndRunForReal pins shellcheck against the real GitHub, approved here as a test may,
// then has a real build of kit fetch it and run it through its link in .kit/bin.
func TestShellcheckPinnedFetchedAndRunForReal(t *testing.T) {
	ctx := context.Background()
	repo, _ := filepath.EvalSymlinks(t.TempDir())
	kit := filepath.Join(t.TempDir(), "kit")
	for _, c := range [][]string{{"git", "init", "-q", repo}, {"go", "build", "-o", kit, "."}} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", c, err, out)
		}
	}
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	d, err := desk()
	if err != nil {
		t.Fatal(err)
	}
	d.Dir = repo
	if err := os.WriteFile(filepath.Join(repo, "kit.yml"), []byte("sources:\n  kit:\n    kind: kit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := toolchain.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := toolchain.Add(ctx, d, r, "kit:shellcheck@0.11.0", false)
	if err != nil {
		t.Fatal(err)
	}
	approval, err := plan.Approve(ctx, p, &fake.Presence{})
	if err != nil {
		t.Fatal(err)
	}
	if result := plan.Apply(ctx, p, approval); result.Err != nil {
		t.Fatal(result.Err)
	}
	// The cache is the test's own: on macOS kit's is under HOME, and on Linux under XDG_CACHE_HOME.
	cache := t.TempDir()
	// kit leaves each tree it fetches read-only, folders too, so the test makes them writable for its own clean-up.
	t.Cleanup(func() {
		filepath.WalkDir(cache, func(at string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				os.Chmod(at, 0o755)
			}
			return nil
		})
	})
	env := append(os.Environ(), "XDG_CACHE_HOME="+cache, "HOME="+cache, "XDG_STATE_HOME="+state)
	// With no trust recorded, a trust for this run alone reaches what kit exec runs.
	once := exec.Command(kit, "exec", "--trust=checkout", "--", "shellcheck", "--version")
	once.Dir, once.Env = repo, env
	if out, err := once.CombinedOutput(); err != nil || !strings.Contains(string(out), "version: 0.11.0") {
		t.Fatalf("kit exec --trust=checkout -- shellcheck --version = %v, %s", err, out)
	}
	// The person trusts the clone, as kit trust asks, approved here as a test may.
	r, _ = toolchain.Open(ctx, d)
	p, _, err = toolchain.TrustPlan(ctx, d, r)
	if err != nil {
		t.Fatal(err)
	}
	if approval, err = plan.Approve(ctx, p, &fake.Presence{}); err != nil {
		t.Fatal(err)
	}
	if result := plan.Apply(ctx, p, approval); result.Err != nil {
		t.Fatal(result.Err)
	}
	fetch := exec.Command(kit, "tools", "fetch")
	fetch.Dir, fetch.Env = repo, env
	if out, err := fetch.CombinedOutput(); err != nil {
		t.Fatalf("kit tools fetch: %v: %s", err, out)
	}
	run := exec.Command(filepath.Join(repo, ".kit/bin/shellcheck"), "--version")
	run.Dir, run.Env = repo, env
	out, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "version: 0.11.0") {
		t.Errorf(".kit/bin/shellcheck --version = %v, %s; want version 0.11.0", err, out)
	}
	status := exec.Command("git", "-C", repo, "status", "--porcelain", "--untracked-files=all")
	if out, _ := status.Output(); strings.Contains(string(out), ".kit/") {
		t.Errorf("git sees what kit placed: %s", out)
	}
}

// TestTidyForReal sweeps a real clone with real git: GitHub stands in as a fake that says each work's change merged,
// and origin, which names GitHub, fetches from a folder of the test's.
func TestTidyForReal(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	git := func(in string, args ...string) string {
		t.Helper()
		all := append([]string{"-C", in, "-c", "user.name=kit", "-c", "user.email=kit@example.com", "-c", "commit.gpgsign=false"}, args...)
		out, err := exec.Command("git", all...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(dir, "init", "-q", "--bare", "-b", "main", "origin.git")
	git(dir, "clone", "-q", dir+"/origin.git", "c")
	c := dir + "/c"
	git(c, "remote", "set-url", "origin", "https://github.com/o/r.git")
	git(c, "config", "url."+dir+"/origin.git.insteadOf", "https://github.com/o/r.git")
	git(c, "commit", "-q", "--allow-empty", "-m", "one")
	git(c, "push", "-q", "origin", "main")
	git(c, "remote", "set-head", "origin", "--auto")
	changes := &fake.Changes{}
	for i, name := range []string{"done", "dirty", "unpushed"} {
		tree := c + "/worktrees/" + name
		git(c, "worktree", "add", "-q", "-b", name, tree)
		git(tree, "commit", "-q", "--allow-empty", "-m", name)
		git(tree, "push", "-q", "origin", name)
		changes.Put("o/r", name, i+1, "merged", git(tree, "rev-parse", "HEAD"))
	}
	if err := os.WriteFile(c+"/worktrees/dirty/new", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	git(c+"/worktrees/unpushed", "commit", "-q", "--allow-empty", "-m", "after")
	done := git(c, "rev-parse", "done")
	// GitHub deletes a branch once its change merges, and main moves on.
	git(dir, "clone", "-q", dir+"/origin.git", "other")
	git(dir+"/other", "commit", "-q", "--allow-empty", "-m", "two")
	git(dir+"/other", "push", "-q", "origin", "main", ":done", ":unpushed")

	d, err := worksDesk()
	if err != nil {
		t.Fatal(err)
	}
	d.Dir, d.Changes = c, changes
	all, _ := cli.Commands()
	var stdout, stderr strings.Builder
	code := cli.Run(context.Background(), all, cli.Works(func() (works.Desk, error) { return d, nil }), []string{"tidy"}, &stdout, &stderr)
	out := stdout.String()
	if code != 0 || !strings.Contains(out, "dirty     worktrees/dirty     dirty") ||
		!strings.Contains(out, "unpushed  worktrees/unpushed  ahead") || !strings.Contains(out, "git branch done "+done) {
		t.Fatalf("kit tidy gave %d:\n%s%s", code, out, stderr.String())
	}
	if _, err := os.Stat(c + "/worktrees/done"); !os.IsNotExist(err) {
		t.Errorf("the tree of done is still there: %v", err)
	}
	branches := git(c, "branch", "--format=%(refname:short)")
	if branches != "dirty\nmain\nunpushed" || git(c, "rev-parse", "main") != git(c, "rev-parse", "origin/main") {
		t.Errorf("after kit tidy, the branches are %q, and main is at %s", branches, git(c, "rev-parse", "main"))
	}
}
