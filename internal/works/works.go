// Package works holds a clone's works, as git and the forge hold them, and the act that tidies them away once their
// change has merged or closed. It may import model, ports, and plan.
//
// A work is one branch, the working tree that has it out, and its change at the forge. kit finds them with git's
// list of the working trees, wherever their folders are, and asks the forge for each branch's change, since a squash
// merge leaves a branch's commits off the default branch, where git alone would never see them as merged.
package works

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
)

// Desk is the machine kit runs on, as tidying sees it: the folder kit runs in, its files, its git, and the forge's
// changes.
type Desk struct {
	Dir     string
	Files   ports.Files
	Git     ports.Git
	Changes ports.Changes
}

// Kept is a work kit tidy keeps, and why, in a word or two: it is in the person's own checkout ("your checkout"),
// or is where kit runs ("here"); its change is still open ("open"), or it has none ("no change"); git worktree lock
// keeps it ("locked"); git sees a change in its tree ("dirty"); its tree holds a file git ignores, which kit did not
// place, as an .env ("ignored"); or none of its changes holds its branch's commit, which is one not pushed, or pushed
// after the change was done with ("ahead").
type Kept struct {
	Branch string `json:"branch"`
	Path   string `json:"path,omitempty"`
	Why    string `json:"why"`
}

// remote is the remote kit tidies against: the one a clone fetches from.
const remote = "origin"

// github reads a repository's owner and name from an address of GitHub's that git fetches from: https, ssh, or
// scp-like, with or without .git.
var github = regexp.MustCompile(`^(?:https://(?:[^@/]+@)?github\.com/|ssh://git@github\.com/|git@github\.com:)([^/]+/[^/]+?)(?:\.git)?/?$`)

// redacted gives an address with no name or token in it, since an address of https can hold a token before its
// host, or in its query: it drops what stands between :// and the last @, and all from a ? or a #. It reads the
// address as text, since a token can hold what no parser of addresses takes.
func redacted(address string) string {
	if scheme := strings.Index(address, "://"); scheme >= 0 {
		if at := strings.LastIndex(address, "@"); at > scheme {
			address = address[:scheme+3] + address[at+1:]
		}
	}
	if at := strings.IndexAny(address, "?#"); at >= 0 {
		address = address[:at]
	}
	return address
}

// Tidy plans the sweep of the clone's works whose change merged or closed at the forge: it fetches, takes away git's
// record of each tree whose folder is gone, removes each work's tree and its branch, and brings the default branch
// up to date. It gives the works it keeps, and why. Each step cannot lose work, so the plan alone approves it.
//
// A branch goes only where the forge holds its commit in one of its changes, which the forge keeps for good. What
// the clone's remote-tracking branches hold does not count: the plan's own fetch prunes them.
func Tidy(ctx context.Context, d Desk) (plan.Plan, []Kept, error) {
	p := plan.Plan{Act: "tidy"}
	here, _, _, err := d.Git.Root(ctx, d.Dir)
	if err != nil {
		return p, nil, err
	}
	trees, err := d.Git.Worktrees(ctx, here)
	if err != nil {
		return p, nil, err
	}
	home := trees[0].Path
	address, err := d.Git.Remote(ctx, home, remote)
	if err != nil {
		return p, nil, err
	}
	found := github.FindStringSubmatch(address)
	if found == nil {
		return p, nil, fmt.Errorf("kit tidy asks GitHub for each branch's change, and %s fetches from %s", remote,
			redacted(address))
	}
	repo := found[1]
	main, err := d.Git.Default(ctx, home, remote)
	if err != nil {
		return p, nil, err
	}
	branches, err := d.Git.Branches(ctx, home)
	if err != nil {
		return p, nil, err
	}
	shown := func(path string) string {
		if rel, ok := strings.CutPrefix(path, home+"/"); ok {
			return rel
		}
		return path
	}
	p.Operations = append(p.Operations, plan.Fetch(d.Git, home, remote))
	// git deletes no branch that a tree it keeps a record of has out, so the records of trees whose folder is gone
	// go first.
	if slices.ContainsFunc(trees, func(t ports.Worktree) bool { return t.Gone && !t.Locked }) {
		p.Operations = append(p.Operations, plan.PruneWorktrees(d.Git, home))
	}
	var kept []Kept
	for _, b := range branches {
		if b.Name == main {
			continue
		}
		at := slices.IndexFunc(trees, func(t ports.Worktree) bool { return t.Branch == b.Name })
		var tree *ports.Worktree
		path := ""
		if at >= 0 {
			tree, path = &trees[at], shown(trees[at].Path)
		}
		why, change, err := judge(ctx, d, repo, b, tree, here)
		if err != nil {
			return p, nil, err
		}
		if why != "" {
			kept = append(kept, Kept{b.Name, path, why})
			continue
		}
		said := fmt.Sprintf("whose change #%d %s", change.Number, change.State)
		if tree != nil && !tree.Gone {
			p.Operations = append(p.Operations, plan.RemoveWorktree(d.Git, d.Files, home, *tree, path, said))
		}
		p.Operations = append(p.Operations, plan.DeleteBranch(d.Git, home, b.Name, b.Tip, said))
	}
	if slices.ContainsFunc(branches, func(b ports.Branch) bool { return b.Name == main }) {
		dir, out := home, false
		if at := slices.IndexFunc(trees, func(t ports.Worktree) bool { return t.Branch == main }); at >= 0 {
			dir, out = trees[at].Path, true
		}
		p.Operations = append(p.Operations, plan.FastForward(d.Git, dir, main, remote+"/"+main, out))
	}
	return p, kept, nil
}

// judge says why kit keeps a branch, and the tree that has it out, or "" where it sweeps them: then it gives the
// change that merged or closed. here is the root of the working tree kit runs in.
func judge(ctx context.Context, d Desk, repo string, b ports.Branch, tree *ports.Worktree, here string) (
	string, ports.Change, error) {
	switch {
	case tree != nil && tree.Main:
		return "your checkout", ports.Change{}, nil
	case tree != nil && tree.Path == here:
		return "here", ports.Change{}, nil
	}
	changes, err := d.Changes.Of(ctx, repo, b.Name)
	switch {
	case err != nil:
		return "", ports.Change{}, err
	case len(changes) == 0:
		return "no change", ports.Change{}, nil
	case slices.ContainsFunc(changes, func(c ports.Change) bool { return c.State == "open" }):
		return "open", ports.Change{}, nil
	case tree != nil && tree.Locked:
		return "locked", ports.Change{}, nil
	}
	if tree != nil && !tree.Gone {
		dirty, err := d.Git.Dirty(ctx, tree.Path)
		if err != nil || dirty {
			return "dirty", ports.Change{}, err
		}
		unplaced, err := plan.Unplaced(ctx, d.Files, d.Git, tree.Path)
		if err != nil || len(unplaced) > 0 {
			return "ignored", ports.Change{}, err
		}
	}
	held, err := holds(ctx, d.Changes, repo, changes, b.Tip)
	if err != nil || !held {
		return "ahead", ports.Change{}, err
	}
	return "", changes[0], nil
}

// holds says whether the forge holds tip in one of changes: as its head, or as a commit its head comes from.
func holds(ctx context.Context, forge ports.Changes, repo string, changes []ports.Change, tip string) (bool, error) {
	if slices.ContainsFunc(changes, func(c ports.Change) bool { return c.Head == tip }) {
		return true, nil
	}
	for _, c := range changes {
		if held, err := forge.Holds(ctx, repo, c.Head, tip); held || err != nil {
			return held, err
		}
	}
	return false, nil
}
