package plan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/ports"
)

// The operations on a clone's git, each of which cannot lose work: none removes a working tree that git sees a
// change in, nor deletes a branch whose commit no remote holds, and each refuses where its facts no longer let it.
// A plan names no tree that holds a file git ignores, but those kit placed.

// Fetch fetches from the remote, and prunes the remote-tracking branches whose branch it no longer has.
func Fetch(git ports.Git, root, remote string) Operation { return fetch{git, root, remote} }

type fetch struct {
	git          ports.Git
	root, remote string
}

func (o fetch) Step() Step {
	return Step{System: "git", Does: "fetch " + o.remote + ", and prune the branches it no longer has",
		Command: "git fetch --prune " + o.remote, Lossless: true}
}

func (o fetch) Facts(context.Context) (string, error) { return "", nil }
func (o fetch) Apply(ctx context.Context) error       { return o.git.Fetch(ctx, o.root, o.remote) }

// Unplaced gives the files git ignores in the working tree at dir that kit did not place: those .kit/.gitignore
// does not name. git removes them with a clean tree, so a tree that holds one is someone's work.
func Unplaced(ctx context.Context, files ports.Files, git ports.Git, dir string) ([]string, error) {
	ignored, err := git.Ignored(ctx, dir)
	if err != nil {
		return nil, err
	}
	placed, err := Placed(files, dir)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ignored, func(name string) bool {
		kit, ok := strings.CutPrefix(name, ".kit/")
		return ok && (kit == ".gitignore" || slices.Contains(placed, kit))
	}), nil
}

// RemoveWorktree removes a working tree, which git refuses where it sees a change in it, and kit where it holds a
// file git ignores that kit did not place; why says, in the plan, why it goes. shown is its path as the plan shows it.
func RemoveWorktree(git ports.Git, files ports.Files, root string, tree ports.Worktree, shown, why string) Operation {
	return removeWorktree{git, files, root, tree, shown, why}
}

type removeWorktree struct {
	git        ports.Git
	files      ports.Files
	root       string
	tree       ports.Worktree
	shown, why string
}

func (o removeWorktree) Step() Step {
	return Step{System: "git", Does: "remove the worktree " + o.shown + ", " + o.why,
		Command: "git worktree remove " + quoted(o.tree.Path), Undoable: true,
		Undo: "git worktree add " + quoted(o.tree.Path) + " " + quoted(o.tree.Branch), Lossless: true}
}

// Facts covers the commit and the branch the tree has out, whether git sees a change in it, and the files it ignores.
func (o removeWorktree) Facts(ctx context.Context) (string, error) {
	trees, err := o.git.Worktrees(ctx, o.root)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(trees, func(t ports.Worktree) bool { return t.Path == o.tree.Path })
	if at < 0 {
		return "absent", nil
	}
	dirty, err := o.git.Dirty(ctx, o.tree.Path)
	if err != nil {
		return "", err
	}
	ignored, err := o.git.Ignored(ctx, o.tree.Path)
	return fmt.Sprintf("%s %s locked=%v dirty=%v ignored=%q", trees[at].Head, trees[at].Branch, trees[at].Locked, dirty,
		ignored), err
}

// Apply asks again, at the moment it removes the tree, for the files git ignores in it that kit did not place.
func (o removeWorktree) Apply(ctx context.Context) error {
	unplaced, err := Unplaced(ctx, o.files, o.git, o.tree.Path)
	switch {
	case err != nil:
		return err
	case len(unplaced) > 0:
		return fmt.Errorf("kit keeps the worktree %s: it holds files git ignores that kit did not place, such as %s",
			o.shown, unplaced[0])
	}
	return o.git.RemoveWorktree(ctx, o.root, o.tree.Path)
}

// PruneWorktrees takes away git's record of each working tree whose folder is gone.
func PruneWorktrees(git ports.Git, root string) Operation { return pruneWorktrees{git, root} }

type pruneWorktrees struct {
	git  ports.Git
	root string
}

func (o pruneWorktrees) Step() Step {
	return Step{System: "git", Does: "take away git's record of each worktree whose folder is gone",
		Command: "git worktree prune", Lossless: true}
}

// Facts covers which working trees are gone.
func (o pruneWorktrees) Facts(ctx context.Context) (string, error) {
	trees, err := o.git.Worktrees(ctx, o.root)
	var gone []string
	for _, t := range trees {
		if t.Gone && !t.Locked {
			gone = append(gone, t.Path)
		}
	}
	return strings.Join(gone, "\n"), err
}

func (o pruneWorktrees) Apply(ctx context.Context) error { return o.git.PruneWorktrees(ctx, o.root) }

// DeleteBranch deletes a branch that still points to tip, where tip is one of heads, the commits the forge holds of
// the branch's changes, or a remote-tracking branch holds it, once a fetch has said what the remote holds. why says,
// in the plan, why it goes.
func DeleteBranch(git ports.Git, root, branch, tip string, heads []string, why string) Operation {
	return deleteBranch{git, root, branch, tip, heads, why}
}

type deleteBranch struct {
	git               ports.Git
	root, branch, tip string
	heads             []string
	why               string
}

func (o deleteBranch) Step() Step {
	return Step{System: "git", Does: "delete the branch " + o.branch + ", at " + short(o.tip) + ", " + o.why,
		Command: "git branch --delete --force " + quoted(o.branch), Undoable: true,
		Undo: "git branch " + quoted(o.branch) + " " + quoted(o.tip), Lossless: true}
}

// Facts covers the commit the branch points to.
func (o deleteBranch) Facts(ctx context.Context) (string, error) {
	branches, err := o.git.Branches(ctx, o.root)
	for _, b := range branches {
		if b.Name == o.branch {
			return b.Tip, err
		}
	}
	return "absent", err
}

// Apply asks again whether a remote holds the branch's commit, since the fetch before it may have pruned the
// remote-tracking branch that held it.
func (o deleteBranch) Apply(ctx context.Context) error {
	held := slices.Contains(o.heads, o.tip)
	if !held {
		var err error
		if held, err = o.git.Held(ctx, o.root, o.tip); err != nil {
			return err
		}
	}
	if !held {
		return fmt.Errorf("kit keeps the branch %s: no remote holds its commit %s", o.branch, short(o.tip))
	}
	return o.git.DeleteBranch(ctx, o.root, o.branch, o.tip)
}

// FastForward moves a branch forward to the remote-tracking branch onto, where it can without a merge. dir is the
// working tree that has the branch out, where out says one does, or else the root.
func FastForward(git ports.Git, dir, branch, onto string, out bool) Operation {
	return fastForward{git, dir, branch, onto, out}
}

type fastForward struct {
	git               ports.Git
	dir, branch, onto string
	out               bool
}

func (o fastForward) Step() Step {
	command := "git -C " + quoted(o.dir) + " merge --ff-only " + quoted(o.onto)
	if !o.out {
		command = "git fetch . " + quoted("refs/remotes/"+o.onto+":refs/heads/"+o.branch)
	}
	return Step{System: "git", Does: "bring " + o.branch + " up to date with " + o.onto + ", where it only moves forward",
		Command: command, Undoable: true, Lossless: true}
}

// Facts covers the commit the branch points to.
func (o fastForward) Facts(ctx context.Context) (string, error) {
	branches, err := o.git.Branches(ctx, o.dir)
	for _, b := range branches {
		if b.Name == o.branch {
			return b.Tip, err
		}
	}
	return "absent", err
}

func (o fastForward) Apply(ctx context.Context) error {
	return o.git.FastForward(ctx, o.dir, o.branch, o.onto)
}

// quoted gives a word of a command as a shell takes it, in single quotes where it holds more than letters, digits,
// and ./:_-. A path can hold anything, and a branch's name can hold ; $ ( ) and a backtick, which git allows.
func quoted(word string) string {
	if word != "" && strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789./:_-") == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// short gives a commit's first twelve characters, as a plan shows it.
func short(commit string) string { return commit[:min(12, len(commit))] }
