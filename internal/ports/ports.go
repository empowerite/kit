package ports

import (
	"context"
	"io"
	"io/fs"
	"time"
)

// Files is the machine's files. Every path is absolute.
type Files interface {
	// Read gives a file's bytes.
	Read(path string) ([]byte, error)
	// Write writes a file, making the directories above it, with perm where the file is new.
	Write(path string, data []byte, perm fs.FileMode) error
	// Link makes path a symbolic link to target.
	Link(target, path string) error
	// ReadLink gives where a symbolic link leads.
	ReadLink(path string) (string, error)
	// Remove removes a file, a link, or an empty directory.
	Remove(path string) error
	// Stat says what is at path, and does not follow a link there.
	Stat(path string) (fs.FileInfo, error)
	// List gives the names of what a directory holds, sorted.
	List(dir string) ([]string, error)
	// Rename moves a file or a directory to a new path.
	Rename(from, to string) error
	// Chmod sets the permission bits of a file or a directory.
	Chmod(path string, perm fs.FileMode) error
	// Stamp says what the system keeps of the file at path, following a link there, that any change to the file
	// changes.
	Stamp(path string) (Stamp, error)
}

// Stamp is what the system keeps of a file that any change to it changes: its device and inode, its size, and when
// it was last modified and last changed. No program of the person's can set a file's change time back.
type Stamp struct {
	Of      string    // the device, inode, size, and both times, in one string to compare
	Changed time.Time // when the file last changed
}

// Clock is the time.
type Clock interface {
	Now() time.Time
}

// Git is what kit asks of git.
type Git interface {
	// Root gives the root of the working tree that holds dir, the folder dir is by its path from the root, "" at the
	// root itself, and the clone's common directory, which every worktree of the clone shares.
	Root(ctx context.Context, dir string) (root, below, common string, err error)
	// Common gives the common directory of the clone whose working tree has its root at root, as Root gives it, from
	// the files git keeps there, without starting git.
	Common(root string) (string, error)
	// Tracked says whether git tracks the file at path, a path from the root.
	Tracked(ctx context.Context, root, path string) (bool, error)

	// Worktrees gives the working trees of the clone whose root is root, its first one first.
	Worktrees(ctx context.Context, root string) ([]Worktree, error)
	// Branches gives the clone's own branches, sorted by name.
	Branches(ctx context.Context, root string) ([]Branch, error)
	// Dirty says whether git sees a change in the working tree at dir: to a file it tracks, or a file it does not
	// track and does not ignore.
	Dirty(ctx context.Context, dir string) (bool, error)
	// Ignored gives the files git ignores in the working tree at dir, by their paths from its root.
	Ignored(ctx context.Context, dir string) ([]string, error)
	// Remote gives the address the remote named remote fetches from, as the clone's config has it.
	Remote(ctx context.Context, root, remote string) (string, error)
	// Default gives the default branch of the remote named remote, as git keeps it, as "main".
	Default(ctx context.Context, root, remote string) (string, error)
	// Fetch fetches from the remote, and prunes the remote-tracking branches whose branch it no longer has.
	Fetch(ctx context.Context, root, remote string) error
	// RemoveWorktree removes the working tree at path, which git refuses where it is dirty or locked.
	RemoveWorktree(ctx context.Context, root, path string) error
	// PruneWorktrees takes away git's record of each working tree whose folder is gone, and that is not locked.
	PruneWorktrees(ctx context.Context, root string) error
	// DeleteBranch deletes the branch, and refuses where it no longer points to tip, or a working tree has it out.
	DeleteBranch(ctx context.Context, root, branch, tip string) error
	// FastForward moves branch forward to the remote-tracking branch onto, as "origin/main", and refuses where that
	// takes a merge. dir is the working tree that has branch out, or the root where none does.
	FastForward(ctx context.Context, dir, branch, onto string) error
}

// Worktree is one working tree of a clone, as git lists it.
type Worktree struct {
	Path   string // the folder, as git keeps it
	Head   string // the commit it has out
	Branch string // the branch it has out, or "" where its HEAD is detached
	Main   bool   // the clone's first working tree, the person's own checkout
	Locked bool   // git worktree lock keeps it
	Gone   bool   // its folder is gone, and git keeps a record of it alone
}

// Branch is one of a clone's own branches: its name, and the commit it points to.
type Branch struct {
	Name, Tip string
}

// Change is a change at the forge, a pull request at GitHub: its number, its state, the last commit of its branch
// the forge holds, and where a person reads it.
type Change struct {
	Number int
	State  string // "open", "merged", or "closed"
	Head   string
	URL    string
}

// Changes reads a forge's changes.
type Changes interface {
	// Of gives the changes of the repository repo, as "owner/name", whose branch is branch, newest first.
	Of(ctx context.Context, repo, branch string) ([]Change, error)
	// Holds says whether the commit head of repo's is commit, or has it among the commits it comes from. A commit the
	// forge does not have, it does not hold. The forge keeps every head a change had, so what one holds stays held.
	Holds(ctx context.Context, repo, head, commit string) (bool, error)
}

// Proof is the proof that a person is there: how it was given, and whether it is weaker than the machine's own, as a
// typed answer at a terminal is. A plan that cannot lose work needs none, and its approval's kind is "plan".
type Proof struct {
	Kind   string `json:"kind"` // "owner", the machine's own proof of its owner, "typed", or "plan"
	Weaker bool   `json:"weaker"`
}

// Presence asks the machine to prove that the person is there, for the reason given, which names what is approved.
// hash is the plan's hash, which a typed answer repeats in part.
type Presence interface {
	Prove(ctx context.Context, reason, hash string) (Proof, error)
}

// Cmd is a program to run: its path or its name, its arguments, its environment (nil for kit's own), where it runs,
// and its streams.
type Cmd struct {
	Path   string
	Args   []string
	Env    []string
	Dir    string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Processes runs programs.
type Processes interface {
	// Run runs a program to its end, and gives its exit status. An error is a program that could not be run.
	Run(ctx context.Context, c Cmd) (int, error)
	// Replace runs a program in kit's place, with kit's own streams: kit ends, and the program goes on as kit's
	// process. A name with no slash is looked for on the PATH that c.Env holds. It returns only with an error.
	Replace(c Cmd) error
}

// Machine is what kit knows of the machine it runs on.
type Machine interface {
	// Platform gives the machine's system and machine, as "darwin/arm64".
	Platform() string
	// Cache gives the folder of kit's cache, which is the person's, one for the machine.
	Cache() (string, error)
	// State gives the folder of what kit keeps of the person's, such as what they trust.
	State() (string, error)
	// Executable gives the path of the kit that runs.
	Executable() (string, error)
	// Environ gives kit's environment, as NAME=value.
	Environ() []string
	// Args gives the words kit was started with, its own name first.
	Args() []string
}

// Asset is one file of a release: where it is downloaded from, and the digest the forge keeps of it, as
// "sha256:<hex>", or "" where it keeps none.
type Asset struct {
	URL, Digest string
}

// Release is one release of a repository: its tag, and whether the forge marks it a pre-release.
type Release struct {
	Tag        string
	Prerelease bool
}

// Releases reads a forge's releases of a repository.
type Releases interface {
	// Assets gives the files of the release with that tag, by their names.
	Assets(ctx context.Context, repo, tag string) (map[string]Asset, error)
	// List gives every release of the repository, newest first, and no draft.
	List(ctx context.Context, repo string) ([]Release, error)
}

// Downloads fetches what an address holds.
type Downloads interface {
	// Get gives what the address holds, and refuses it where it holds more than limit bytes.
	Get(ctx context.Context, url string, limit int64) ([]byte, error)
}
