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
