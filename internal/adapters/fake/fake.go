package fake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// entry is one thing at a path of the fake files: a file, a link, or a directory, when it was made, and the count
// and the time of its last change, which its stamp gives.
type entry struct {
	data    []byte
	perm    fs.FileMode
	link    string
	dir     bool
	made    time.Time
	change  int
	changed time.Time
}

// Files is a machine's files, in memory. Fail makes an act fail: its key is the act's name and the path, as
// "write /a/b", or a path's start followed by *, as "write /a/b.part-*", and its value is the error the act gives.
// Now is the time each thing made, or changed, is stamped with, and Umask takes bits from the mode of what is made.
type Files struct {
	at      map[string]*entry
	Fail    map[string]error
	Now     time.Time
	Umask   fs.FileMode // the bits taken out of the mode of what is made, as the system's umask does
	changes int
}

// changed marks a change to an entry, as the system's change time does: no two changes stamp it alike.
func (f *Files) changed(e *entry) *entry {
	f.changes++
	e.change, e.changed = f.changes, f.Now
	return e
}

// NewFiles gives files that hold nothing but the root.
func NewFiles() *Files {
	return &Files{at: map[string]*entry{"/": {dir: true, perm: 0o755}}, Fail: map[string]error{}}
}

func (f *Files) failing(act, name string) error {
	if err, ok := f.Fail[act+" "+name]; ok {
		return err
	}
	for key, err := range f.Fail {
		if start, ok := strings.CutSuffix(key, "*"); ok && strings.HasPrefix(act+" "+name, start) {
			return err
		}
	}
	return nil
}

// writable refuses an act that adds or takes out name where the directory that holds it is read-only, as the system
// does.
func (f *Files) writable(op, name string) error {
	if e, ok := f.at[path.Dir(name)]; ok && e.dir && e.perm&0o200 == 0 {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
	}
	return nil
}

// parent makes the directories above name, as Write does.
func (f *Files) parent(name string) error {
	dir := path.Dir(name)
	if e, ok := f.at[dir]; ok && !e.dir {
		return &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrExist}
	}
	return f.MakeDir(dir)
}

func (f *Files) Read(name string) ([]byte, error) {
	if err := f.failing("read", name); err != nil {
		return nil, err
	}
	at := name
	e, ok := f.at[at]
	for ok && e.link != "" {
		at = f.resolve(at, e.link)
		e, ok = f.at[at]
	}
	if !ok || e.dir {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte{}, e.data...), nil
}

// resolve gives the path a link at name to target leads to.
func (f *Files) resolve(name, target string) string {
	if path.IsAbs(target) {
		return target
	}
	return path.Join(path.Dir(name), target)
}

func (f *Files) Write(name string, data []byte, perm fs.FileMode) error {
	if err := f.failing("write", name); err != nil {
		return err
	}
	if err := f.parent(name); err != nil {
		return err
	}
	if e, ok := f.at[name]; ok {
		if e.dir || e.perm&0o200 == 0 {
			return &fs.PathError{Op: "write", Path: name, Err: fs.ErrPermission}
		}
		f.changed(e).data = slices.Clone(data)
		return nil
	}
	if err := f.writable("open", name); err != nil {
		return err
	}
	f.at[name] = f.changed(&entry{data: slices.Clone(data), perm: perm &^ f.Umask, made: f.Now})
	return nil
}

func (f *Files) Link(target, name string) error {
	if err := f.failing("link", name); err != nil {
		return err
	}
	if _, ok := f.at[name]; ok {
		return &fs.PathError{Op: "symlink", Path: name, Err: fs.ErrExist}
	}
	if err := f.parent(name); err != nil {
		return err
	}
	if err := f.writable("symlink", name); err != nil {
		return err
	}
	f.at[name] = &entry{link: target, perm: 0o777, made: f.Now}
	return nil
}

func (f *Files) ReadLink(name string) (string, error) {
	e, ok := f.at[name]
	if !ok || e.link == "" {
		return "", &fs.PathError{Op: "readlink", Path: name, Err: fs.ErrInvalid}
	}
	return e.link, nil
}

func (f *Files) Remove(name string) error {
	if err := f.failing("remove", name); err != nil {
		return err
	}
	if _, ok := f.at[name]; !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	if len(f.under(name)) > 0 {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrExist}
	}
	if err := f.writable("remove", name); err != nil {
		return err
	}
	delete(f.at, name)
	return nil
}

// under gives the paths below name.
func (f *Files) under(name string) []string {
	var found []string
	for p := range f.at {
		if p != name && strings.HasPrefix(p, strings.TrimSuffix(name, "/")+"/") {
			found = append(found, p)
		}
	}
	slices.Sort(found)
	return found
}

func (f *Files) Stat(name string) (fs.FileInfo, error) {
	if err := f.failing("stat", name); err != nil {
		return nil, err
	}
	e, ok := f.at[name]
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	mode := e.perm
	switch {
	case e.dir:
		mode |= fs.ModeDir
	case e.link != "":
		mode |= fs.ModeSymlink
	}
	return info{path.Base(name), int64(len(e.data)), mode, e.made}, nil
}

func (f *Files) List(dir string) ([]string, error) {
	if err := f.failing("list", dir); err != nil {
		return nil, err
	}
	e, ok := f.at[path.Clean(dir)]
	switch {
	case !ok:
		return nil, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrNotExist}
	case !e.dir:
		return nil, &fs.PathError{Op: "readdirent", Path: dir, Err: fs.ErrInvalid}
	}
	var names []string
	for _, p := range f.under(dir) {
		if path.Dir(p) == path.Clean(dir) {
			names = append(names, path.Base(p))
		}
	}
	return names, nil
}

func (f *Files) MakeDir(name string) error {
	if err := f.failing("mkdir", name); err != nil {
		return err
	}
	for dir := name; dir != "/"; dir = path.Dir(dir) {
		if e, ok := f.at[dir]; ok && !e.dir {
			return &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrExist}
		}
	}
	var missing []string
	for dir := name; dir != "/"; dir = path.Dir(dir) {
		if _, ok := f.at[dir]; !ok {
			missing = append(missing, dir)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if err := f.writable("mkdir", missing[len(missing)-1]); err != nil {
		return err
	}
	for _, dir := range missing {
		f.at[dir] = &entry{dir: true, perm: 0o755 &^ f.Umask, made: f.Now}
	}
	return nil
}

func (f *Files) Rename(from, to string) error {
	if err := f.failing("rename", from); err != nil {
		return err
	}
	e, ok := f.at[from]
	if !ok {
		return &fs.PathError{Op: "rename", Path: from, Err: fs.ErrNotExist}
	}
	if len(f.under(to)) > 0 {
		return &fs.PathError{Op: "rename", Path: to, Err: fs.ErrExist}
	}
	if err := f.parent(to); err != nil {
		return err
	}
	if err := errors.Join(f.writable("rename", from), f.writable("rename", to)); err != nil {
		return err
	}
	for _, p := range f.under(from) {
		f.at[to+strings.TrimPrefix(p, from)] = f.at[p]
		delete(f.at, p)
	}
	delete(f.at, from)
	f.at[to] = f.changed(e)
	return nil
}

func (f *Files) Chmod(name string, perm fs.FileMode) error {
	if err := f.failing("chmod", name); err != nil {
		return err
	}
	e, ok := f.at[name]
	if !ok {
		return &fs.PathError{Op: "chmod", Path: name, Err: fs.ErrNotExist}
	}
	f.changed(e).perm = perm
	return nil
}

func (f *Files) Stamp(name string) (ports.Stamp, error) {
	if err := f.failing("stamp", name); err != nil {
		return ports.Stamp{}, err
	}
	at := name
	e, ok := f.at[at]
	for ok && e.link != "" {
		at = f.resolve(at, e.link)
		e, ok = f.at[at]
	}
	if !ok {
		return ports.Stamp{}, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return ports.Stamp{Of: fmt.Sprintf("%s %d %d", at, len(e.data), e.change), Changed: e.changed}, nil
}

// Paths gives every path the files hold, but the root, sorted.
func (f *Files) Paths() []string { return f.under("/") }

// info is what Stat says of a fake file.
type info struct {
	name string
	size int64
	mode fs.FileMode
	made time.Time
}

func (i info) Name() string       { return i.name }
func (i info) Size() int64        { return i.size }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return i.made }
func (i info) IsDir() bool        { return i.mode.IsDir() }
func (i info) Sys() any           { return nil }

// Clock is a clock that says the time it is set to.
type Clock struct{ T time.Time }

func (c *Clock) Now() time.Time { return c.T }

// Git is a git that knows one clone: the root of its working tree, its common directory, and the paths it tracks.
// Roots gives the common directory of each other working tree's root it knows.
//
// It knows the clone's working trees and branches too, which its acts change as git's do: Trees, and Heads, each
// branch's commit. Dirt holds the working trees git sees a change in, Remotes each remote's address, Tracking each
// remote-tracking branch's commit, as "origin/main", Defaults each remote's default branch, and Ignores the files git
// ignores in each working tree. Fetched, where it is set, changes them as a fetch does. Did holds each act done, as
// "fetch origin"; Fails, keyed so, makes that act fail, and makes a read fail, as "branches", once Before, keyed so
// too, has let it be done as many times as it says.
type Git struct {
	RootDir, CommonDir string
	Below              string // the folder the desk is in, by its path from RootDir
	Roots              map[string]string
	Tracks             map[string]bool
	Err                error

	Trees    []ports.Worktree
	Heads    map[string]string
	Dirt     map[string]bool
	Remotes  map[string]string
	Tracking map[string]string
	Defaults map[string]string
	Ignores  map[string][]string
	Fetched  func(*Git)
	Did      []string
	Fails    map[string]error
	Before   map[string]int
}

// NewClone gives a git of a clone at root, whose origin fetches from address, with main out in its checkout at the
// commit m, which is origin's default branch and where origin/main is too.
func NewClone(root, address string) *Git {
	return &Git{RootDir: root, CommonDir: root + "/.git",
		Trees: []ports.Worktree{{Path: root, Head: "m", Branch: "main", Main: true}}, Heads: map[string]string{"main": "m"},
		Dirt: map[string]bool{}, Remotes: map[string]string{"origin": address},
		Tracking: map[string]string{"origin/main": "m"}, Defaults: map[string]string{"origin": "main"},
		Fails: map[string]error{}, Before: map[string]int{}}
}

// Work gives the clone a branch at the commit tip, out in a working tree at path, where path is not "".
func (g *Git) Work(branch, tip, path string) *Git {
	g.Heads[branch] = tip
	if path != "" {
		g.Trees = append(g.Trees, ports.Worktree{Path: path, Head: tip, Branch: branch})
	}
	return g
}

// read gives the error of a read that Fails names, once Before has let it be done as many times as it says.
func (g *Git) read(key string) error {
	if g.Before[key] > 0 {
		g.Before[key]--
		return nil
	}
	return g.Fails[key]
}

// act does an act's part that all share: it fails where Fails says, and is kept in Did where it does not.
func (g *Git) act(words ...string) error {
	done := strings.Join(words, " ")
	if err := g.Fails[done]; err != nil {
		return err
	}
	g.Did = append(g.Did, done)
	return nil
}

func (g *Git) Worktrees(context.Context, string) ([]ports.Worktree, error) {
	return slices.Clone(g.Trees), g.read("worktrees")
}

func (g *Git) Branches(context.Context, string) ([]ports.Branch, error) {
	var branches []ports.Branch
	for _, name := range slices.Sorted(maps.Keys(g.Heads)) {
		branches = append(branches, ports.Branch{Name: name, Tip: g.Heads[name]})
	}
	return branches, g.read("branches")
}

func (g *Git) Dirty(_ context.Context, dir string) (bool, error) {
	return g.Dirt[dir], g.read("status " + dir)
}

func (g *Git) Ignored(_ context.Context, dir string) ([]string, error) {
	return slices.Clone(g.Ignores[dir]), g.read("ignored " + dir)
}

func (g *Git) Remote(_ context.Context, _, remote string) (string, error) {
	if url, ok := g.Remotes[remote]; ok {
		return url, nil
	}
	return "", fmt.Errorf("git remote: error: No such remote '%s'", remote)
}

func (g *Git) Default(_ context.Context, _, remote string) (string, error) {
	if branch, ok := g.Defaults[remote]; ok {
		return branch, nil
	}
	return "", fmt.Errorf("git symbolic-ref: fatal: ref refs/remotes/%s/HEAD is not a symbolic ref", remote)
}

func (g *Git) Fetch(_ context.Context, _, remote string) error {
	if err := g.act("fetch", remote); err != nil {
		return err
	}
	if g.Fetched != nil {
		g.Fetched(g)
	}
	return nil
}

// tree gives the index in Trees of the working tree at path, or -1.
func (g *Git) tree(path string) int {
	return slices.IndexFunc(g.Trees, func(t ports.Worktree) bool { return t.Path == path })
}

func (g *Git) RemoveWorktree(_ context.Context, _, path string) error {
	at := g.tree(path)
	switch {
	case at < 0:
		return fmt.Errorf("git worktree: fatal: '%s' is not a working tree", path)
	case g.Trees[at].Main:
		return fmt.Errorf("git worktree: fatal: '%s' is a main working tree", path)
	case g.Trees[at].Locked:
		return fmt.Errorf("git worktree: fatal: cannot remove a locked working tree")
	case g.Dirt[path]:
		return fmt.Errorf("git worktree: fatal: '%s' contains modified or untracked files, use --force to delete it", path)
	}
	if err := g.act("remove", path); err != nil {
		return err
	}
	g.Trees = slices.Delete(g.Trees, at, at+1)
	return nil
}

func (g *Git) PruneWorktrees(context.Context, string) error {
	if err := g.act("prune"); err != nil {
		return err
	}
	g.Trees = slices.DeleteFunc(g.Trees, func(t ports.Worktree) bool { return t.Gone && !t.Locked })
	return nil
}

func (g *Git) DeleteBranch(_ context.Context, _, branch, tip string) error {
	switch now, ok := g.Heads[branch]; {
	case !ok:
		return fmt.Errorf("git rev-parse: there is no branch %s", branch)
	case now != tip:
		return fmt.Errorf("git: %s points to %s now, not to %s", branch, now, tip)
	case slices.ContainsFunc(g.Trees, func(t ports.Worktree) bool { return t.Branch == branch }):
		return fmt.Errorf("git branch: error: cannot delete branch '%s' used by a worktree", branch)
	}
	if err := g.act("delete", branch); err != nil {
		return err
	}
	delete(g.Heads, branch)
	return nil
}

func (g *Git) FastForward(_ context.Context, dir, branch, onto string) error {
	if err := g.act("forward", dir, branch, onto); err != nil {
		return err
	}
	g.Heads[branch] = g.Tracking[onto]
	for i, t := range g.Trees {
		if t.Branch == branch {
			g.Trees[i].Head = g.Tracking[onto]
		}
	}
	return nil
}

// Changes is a forge's changes, by repository and branch, as "owner/name branch". Err is what Of gives, and Asked
// keeps what each call asked for. Comes gives, for each head of a change's, the commits it comes from, and Holding is
// the error Holds gives.
type Changes struct {
	Held    map[string][]ports.Change
	Err     error
	Asked   []string
	Comes   map[string][]string
	Holding error
}

// Put gives the forge a change of repo's whose branch is branch, and whose branch's last commit is head.
func (c *Changes) Put(repo, branch string, number int, state, head string) *Changes {
	if c.Held == nil {
		c.Held = map[string][]ports.Change{}
	}
	key := repo + " " + branch
	c.Held[key] = append(c.Held[key], ports.Change{Number: number, State: state, Head: head})
	return c
}

func (c *Changes) Of(_ context.Context, repo, branch string) ([]ports.Change, error) {
	c.Asked = append(c.Asked, repo+" "+branch)
	return slices.Clone(c.Held[repo+" "+branch]), c.Err
}

func (c *Changes) Holds(_ context.Context, repo, head, commit string) (bool, error) {
	c.Asked = append(c.Asked, repo+" "+head+" holds "+commit)
	return head == commit || slices.Contains(c.Comes[head], commit), c.Holding
}

func (g *Git) Root(context.Context, string) (string, string, string, error) {
	return g.RootDir, g.Below, g.CommonDir, g.Err
}

func (g *Git) Common(root string) (string, error) {
	switch common, ok := g.Roots[root]; {
	case g.Err != nil:
		return "", g.Err
	case ok:
		return common, nil
	case root == g.RootDir:
		return g.CommonDir, nil
	}
	return "", fmt.Errorf("git: %s is the root of no working tree", root)
}

func (g *Git) Tracked(_ context.Context, _, name string) (bool, error) { return g.Tracks[name], g.Err }

// Presence gives the proof it is set to, or the error, and keeps each reason it was asked for.
type Presence struct {
	Proof ports.Proof
	Err   error
	Asked []string
}

func (p *Presence) Prove(_ context.Context, reason, _ string) (ports.Proof, error) {
	p.Asked = append(p.Asked, reason)
	return p.Proof, p.Err
}

// Processes runs nothing: it keeps each program it is asked to run, and answers as Answer says, or, with no Answer,
// prints what Prints holds for the program's arguments, joined by a space, and ends well. A program kit is replaced
// by is kept in Replaced, and Replace gives ReplaceErr.
type Processes struct {
	Runs       []ports.Cmd
	Answer     func(c ports.Cmd) (int, error)
	Prints     map[string]string
	Replaced   []ports.Cmd
	ReplaceErr error
}

func (p *Processes) Run(_ context.Context, c ports.Cmd) (int, error) {
	p.Runs = append(p.Runs, c)
	if p.Answer != nil {
		return p.Answer(c)
	}
	if c.Stdout != nil {
		io.WriteString(c.Stdout, p.Prints[strings.Join(c.Args, " ")])
	}
	return 0, nil
}

func (p *Processes) Replace(c ports.Cmd) error {
	p.Replaced = append(p.Replaced, c)
	return p.ReplaceErr
}

// Machine is a machine of the test's making.
type Machine struct {
	OS, Arch, CacheDir, StateDir, Kit string
	Env, Argv                         []string
	Err                               error // what Cache, State, and Executable give
	StateErr                          error // what State gives, where Err is nil
}

func (m *Machine) Platform() string            { return m.OS + "/" + m.Arch }
func (m *Machine) Cache() (string, error)      { return m.CacheDir, m.Err }
func (m *Machine) State() (string, error)      { return m.StateDir, errors.Join(m.Err, m.StateErr) }
func (m *Machine) Executable() (string, error) { return m.Kit, m.Err }
func (m *Machine) Environ() []string           { return m.Env }
func (m *Machine) Args() []string              { return m.Argv }

// Releases is a forge's releases, in memory: each file by its repository, tag, and name, and the pre-releases.
type Releases struct {
	Files map[string]ports.Asset // by "repo tag name"
	Pre   map[string]bool        // by "repo tag"
}

// Put puts a file in a release, at an address, with the digest the forge keeps of it.
func (r *Releases) Put(repo, tag, name, url, digest string) {
	if r.Files == nil {
		r.Files = map[string]ports.Asset{}
	}
	r.Files[repo+" "+tag+" "+name] = ports.Asset{URL: url, Digest: digest}
}

func (r *Releases) Assets(_ context.Context, repo, tag string) (map[string]ports.Asset, error) {
	assets := map[string]ports.Asset{}
	for key, a := range r.Files {
		if name, ok := strings.CutPrefix(key, repo+" "+tag+" "); ok {
			assets[name] = a
		}
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("github: %s has no release %s", repo, tag)
	}
	return assets, nil
}

// List gives each release the files are of, by its tag, in reverse order of the tags: kit sorts them itself.
func (r *Releases) List(_ context.Context, repo string) ([]ports.Release, error) {
	tags := map[string]bool{}
	for key := range r.Files {
		if rest, ok := strings.CutPrefix(key, repo+" "); ok {
			tag, _, _ := strings.Cut(rest, " ")
			tags[tag] = true
		}
	}
	var list []ports.Release
	for _, tag := range slices.Backward(slices.Sorted(maps.Keys(tags))) {
		list = append(list, ports.Release{Tag: tag, Prerelease: r.Pre[repo+" "+tag]})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("github: %s has no release", repo)
	}
	return list, nil
}

// Downloads is what each address holds, in memory.
type Downloads map[string][]byte

func (d Downloads) Get(_ context.Context, url string, limit int64) ([]byte, error) {
	if body, ok := d[url]; ok {
		if int64(len(body)) > limit {
			return nil, fmt.Errorf("download: %s holds more than %d bytes", url, limit)
		}
		return body, nil
	}
	return nil, fmt.Errorf("download: %s: 404", url)
}
