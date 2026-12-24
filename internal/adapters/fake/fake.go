package fake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
// Now is the time each thing made, or changed, is stamped with.
type Files struct {
	at      map[string]*entry
	Fail    map[string]error
	Now     time.Time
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
	f.at[name] = f.changed(&entry{data: slices.Clone(data), perm: perm, made: f.Now})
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
	for dir := name; dir != "/"; dir = path.Dir(dir) {
		if _, ok := f.at[dir]; !ok {
			f.at[dir] = &entry{dir: true, perm: 0o755, made: f.Now}
		}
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
type Git struct {
	RootDir, CommonDir string
	Below              string // the folder the desk is in, by its path from RootDir
	Roots              map[string]string
	Tracks             map[string]bool
	Err                error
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

// Releases is a forge's releases, in memory: each file by its repository, tag, and name.
type Releases struct {
	Files map[string]ports.Asset // by "repo tag name"
	Tags  map[string]string      // a repository's newest tag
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

func (r *Releases) Newest(_ context.Context, repo string) (string, error) {
	if tag, ok := r.Tags[repo]; ok {
		return tag, nil
	}
	return "", fmt.Errorf("github: %s has no release", repo)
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
