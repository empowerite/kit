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
}

// Proof is the proof that a person is there: how it was given, and whether it is weaker than the machine's own, as a
// typed answer at a terminal is.
type Proof struct {
	Kind   string `json:"kind"` // "owner", the machine's own proof of its owner, or "typed"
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

// Releases reads a forge's releases of a repository.
type Releases interface {
	// Assets gives the files of the release with that tag, by their names.
	Assets(ctx context.Context, repo, tag string) (map[string]Asset, error)
	// Newest gives the tag of the repository's newest release.
	Newest(ctx context.Context, repo string) (string, error)
}

// Downloads fetches what an address holds.
type Downloads interface {
	// Get gives what the address holds, and refuses it where it holds more than limit bytes.
	Get(ctx context.Context, url string, limit int64) ([]byte, error)
}
