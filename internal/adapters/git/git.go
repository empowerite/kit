package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/empowerite/kit/internal/ports"
)

// Git is the machine's git, which it runs through processes.
type Git struct{ processes ports.Processes }

// New gives the git that processes run.
func New(processes ports.Processes) Git { return Git{processes} }

// git runs git with args, and gives its status and what it printed.
func (g Git) git(ctx context.Context, args ...string) (int, string, error) {
	var out, said bytes.Buffer
	code, err := g.processes.Run(ctx, ports.Cmd{Path: "git", Args: args, Stdout: &out, Stderr: &said})
	if err != nil {
		return code, "", fmt.Errorf("git: %w", err)
	}
	if code > 1 {
		return code, "", fmt.Errorf("git: %s", strings.TrimSpace(said.String()))
	}
	return code, out.String(), nil
}

// Root asks git for the root of the working tree and for the folder dir is below it, which git gives however dir is
// spelled, through a link or in another case; and it reads the common directory as Common does, so that the two
// always give it alike.
func (g Git) Root(ctx context.Context, dir string) (string, string, string, error) {
	code, out, err := g.git(ctx, "-C", dir, "rev-parse", "--show-toplevel", "--show-prefix")
	lines := strings.Split(out, "\n")
	switch {
	case err != nil:
		return "", "", "", err
	case code != 0 || len(lines) != 3 || lines[0] == "" || lines[2] != "":
		return "", "", "", fmt.Errorf("git: %s is in no working tree of a clone", dir)
	}
	common, err := g.Common(lines[0])
	return lines[0], strings.TrimSuffix(lines[1], "/"), common, err
}

// Common reads the common directory from what git keeps at the root, with no link in its path. In a clone's first
// working tree, .git is the common directory. In another, .git is a file that names the worktree's own directory,
// and its commondir names the common one; where there is no commondir, as in a submodule, the directory .git names
// is the common one.
func (Git) Common(root string) (string, error) {
	dotgit := filepath.Join(root, ".git")
	info, err := os.Lstat(dotgit)
	switch {
	case err != nil:
		return "", fmt.Errorf("git: %s is the root of no working tree", root)
	case info.IsDir():
		return real(dotgit)
	}
	text, err := os.ReadFile(dotgit)
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(text)), "gitdir: ")
	if err != nil || !ok {
		return "", fmt.Errorf("git: %s does not name the worktree's directory", dotgit)
	}
	gitdir = beside(root, gitdir)
	named, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return real(gitdir)
	}
	return real(beside(gitdir, strings.TrimSpace(string(named))))
}

// beside gives a path that git wrote, from the directory it is written in where it is not absolute.
func beside(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// real gives a directory's path with no link in it.
func real(dir string) (string, error) {
	path, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("git: %w", err)
	}
	return path, nil
}

func (g Git) Tracked(ctx context.Context, root, path string) (bool, error) {
	code, _, err := g.git(ctx, "-C", root, "ls-files", "--error-unmatch", "--", path)
	return code == 0 && err == nil, err
}

// do runs git with args, and gives an error that says what git said where it does not end well.
func (g Git) do(ctx context.Context, args ...string) (string, error) {
	var out, said bytes.Buffer
	code, err := g.processes.Run(ctx, ports.Cmd{Path: "git", Args: args, Stdout: &out, Stderr: &said})
	switch {
	case err != nil:
		return "", fmt.Errorf("git: %w", err)
	case code != 0:
		return "", fmt.Errorf("git %s: %s", args[2], strings.TrimSpace(said.String()))
	}
	return out.String(), nil
}

// Worktrees reads git's list of the working trees, as git worktree list --porcelain -z gives it: each line ends in
// a NUL, and each tree in one more.
func (g Git) Worktrees(ctx context.Context, root string) ([]ports.Worktree, error) {
	out, err := g.do(ctx, "-C", root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var trees []ports.Worktree
	var tree *ports.Worktree
	for _, line := range strings.Split(out, "\x00") {
		word, rest, _ := strings.Cut(line, " ")
		switch {
		case word == "worktree":
			trees = append(trees, ports.Worktree{Path: rest, Main: len(trees) == 0})
			tree = &trees[len(trees)-1]
		case tree == nil:
		case word == "HEAD":
			tree.Head = rest
		case word == "branch":
			tree.Branch = strings.TrimPrefix(rest, "refs/heads/")
		case word == "locked":
			tree.Locked = true
		case word == "prunable":
			tree.Gone = true
		}
	}
	return trees, nil
}

// Branches reads the clone's own branches, each on a line of its own, its name and its commit apart by a NUL. No
// branch's name holds a NUL or a line's end, as git refuses both.
func (g Git) Branches(ctx context.Context, root string) ([]ports.Branch, error) {
	out, err := g.do(ctx, "-C", root, "for-each-ref", "--format=%(refname:strip=2)%00%(objectname)", "refs/heads/")
	var branches []ports.Branch
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if name, tip, ok := strings.Cut(line, "\x00"); ok {
			branches = append(branches, ports.Branch{Name: name, Tip: tip})
		}
	}
	return branches, err
}

func (g Git) Dirty(ctx context.Context, dir string) (bool, error) {
	out, err := g.do(ctx, "-C", dir, "status", "--porcelain", "-z", "--untracked-files=all")
	return out != "", err
}

func (g Git) Ignored(ctx context.Context, dir string) ([]string, error) {
	out, err := g.do(ctx, "-C", dir, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	files := []string{}
	for _, name := range strings.Split(out, "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, err
}

// Held asks git for one commit that commit holds and no remote-tracking branch does: there is none where a remote
// holds commit.
func (g Git) Held(ctx context.Context, root, commit string) (bool, error) {
	out, err := g.do(ctx, "-C", root, "rev-list", "-n", "1", commit, "--not", "--remotes")
	return out == "" && err == nil, err
}

// Remote reads the address as the clone's config has it, before git rewrites it by any insteadOf.
func (g Git) Remote(ctx context.Context, root, remote string) (string, error) {
	out, err := g.do(ctx, "-C", root, "config", "--get", "remote."+remote+".url")
	if err != nil {
		return "", fmt.Errorf("git: the clone has no remote %s", remote)
	}
	return strings.TrimSpace(out), nil
}

func (g Git) Default(ctx context.Context, root, remote string) (string, error) {
	out, err := g.do(ctx, "-C", root, "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return "", fmt.Errorf("%w (git remote set-head %s --auto names the default branch)", err, remote)
	}
	return strings.TrimPrefix(strings.TrimSpace(out), remote+"/"), nil
}

func (g Git) Fetch(ctx context.Context, root, remote string) error {
	_, err := g.do(ctx, "-C", root, "fetch", "--prune", "--quiet", remote)
	return err
}

func (g Git) RemoveWorktree(ctx context.Context, root, path string) error {
	_, err := g.do(ctx, "-C", root, "worktree", "remove", path)
	return err
}

func (g Git) PruneWorktrees(ctx context.Context, root string) error {
	_, err := g.do(ctx, "-C", root, "worktree", "prune")
	return err
}

func (g Git) DeleteBranch(ctx context.Context, root, branch, tip string) error {
	out, err := g.do(ctx, "-C", root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if now := strings.TrimSpace(out); err == nil && now != tip {
		err = fmt.Errorf("git: %s points to %s now, not to %s", branch, now, tip)
	}
	if err == nil {
		_, err = g.do(ctx, "-C", root, "branch", "--delete", "--force", branch)
	}
	return err
}

// FastForward merges where dir has branch out, and otherwise fetches from the clone itself, which moves the branch
// only forward.
func (g Git) FastForward(ctx context.Context, dir, branch, onto string) error {
	_, out, err := g.git(ctx, "-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	switch {
	case err != nil:
		return err
	case strings.TrimSpace(out) == branch:
		_, err = g.do(ctx, "-C", dir, "merge", "--ff-only", "--quiet", "refs/remotes/"+onto)
	default:
		_, err = g.do(ctx, "-C", dir, "fetch", "--quiet", ".", "refs/remotes/"+onto+":refs/heads/"+branch)
	}
	return err
}
