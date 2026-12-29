package toolchain

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
	"github.com/empowerite/kit/internal/sources"
)

// direnv is what kit env --shell=direnv prints, for an .envrc at the root: direnv's own words, with kit.yml and
// kit.lock watched, so that direnv loads the environment again when a pin changes.
const direnv = "PATH_add .kit/bin\nwatch_file kit.yml kit.lock\n"

// kitEnv is what .kit/env holds: the same words, for direnv's source_env .kit/env, which reads them from .kit/.
const kitEnv = "PATH_add bin\nwatch_file ../kit.yml ../kit.lock\n"

// treeOf gives the folder of the cache that holds a file's tree: named for the tree's digest, so that a tree is kept
// once, whichever pins and programs it serves.
func treeOf(cache string, f LockedFile) string { return cache + "/trees/" + hexOf(f.Tree) }

// programOf gives where the cache keeps a program: in its file's tree, at its path there.
func programOf(cache string, f LockedFile, p LockedProgram) string {
	return treeOf(cache, f) + "/" + p.Path
}

// hexOf gives a digest's hex, without its "sha256:".
func hexOf(digest string) string { return strings.TrimPrefix(digest, "sha256:") }

// whole says whether a folder of the cache is whole: it is named for its digest only once it is.
func whole(files ports.Files, dir string) (bool, error) {
	_, err := files.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// stale is the age past which a part of the cache was left by a fetch that stopped: no fetch kit waits for runs as
// long.
const stale = time.Hour

// fill makes a tree's folder of the cache, which is not there yet. It lays the tree out in a part named for this
// fetch alone, so that two fetches of one tool at once never write into one part, makes it read-only, holds what the
// part holds to the tree's digest, as a file system that takes two names for one could keep another tree, and names
// the folder for its digest only once the tree is whole. Where another fetch named the folder first, that folder is
// kept, and this part goes.
func fill(files ports.Files, clock ports.Clock, dir, url string, nodes []Node, bodies map[string][]byte) error {
	if err := sweep(files, clock, path.Dir(dir)); err != nil {
		return err
	}
	part := dir + ".part-" + rand.Text()
	err := lay(files, part, nodes, bodies)
	if err == nil {
		var laid []Node
		laid, err = treeIn(files, part)
		if got, want := TreeDigest(laid), TreeDigest(nodes); err == nil && got != want {
			err = fmt.Errorf("kit laid out the tree of %s in the cache, and the cache holds another: its digest is %s, "+
				"and kit.lock names %s", url, got, want)
		}
	}
	if err == nil {
		err = files.Rename(part, dir)
	}
	if err == nil {
		return nil
	}
	if ready, _ := whole(files, dir); !ready {
		return errors.Join(err, scrap(files, part))
	}
	return scrap(files, part)
}

// lay writes a tree into a folder: each file, read-only, with its mode, and then each link, so that no file is
// written through a link; then each folder, read-only, those deepest first, so that a folder takes what it holds
// before it takes nothing more.
func lay(files ports.Files, at string, nodes []Node, bodies map[string][]byte) error {
	folders := map[string]bool{at: true}
	linksLast := slices.SortedStableFunc(slices.Values(nodes), func(a, b Node) int {
		return cmp.Compare(a.Mode&fs.ModeSymlink, b.Mode&fs.ModeSymlink)
	})
	for _, n := range linksLast {
		p := at + "/" + n.Path
		for dir := path.Dir(p); dir != at; dir = path.Dir(dir) {
			folders[dir] = true
		}
		var err error
		if n.Mode&fs.ModeSymlink != 0 {
			err = files.Link(n.Link, p)
		} else if err = files.Write(p, bodies[n.Path], n.Mode.Perm()); err == nil {
			// The system's umask takes bits from a file's mode as it is made: the tree's mode is set whole.
			err = files.Chmod(p, n.Mode.Perm())
		}
		if err != nil {
			return err
		}
	}
	deepest := slices.SortedFunc(maps.Keys(folders), func(a, b string) int {
		return cmp.Or(len(b)-len(a), strings.Compare(a, b))
	})
	for _, dir := range deepest {
		if err := files.Chmod(dir, 0o555); err != nil {
			return err
		}
	}
	return nil
}

// sweep takes out the parts of the cache that fetches left when they stopped. A part that is gone already was taken
// out by another kit that swept at the same time.
func sweep(files ports.Files, clock ports.Clock, trees string) error {
	names, err := files.List(trees)
	if err != nil {
		return gone(err)
	}
	for _, name := range names {
		if !strings.Contains(name, ".part") {
			continue
		}
		info, err := files.Stat(trees + "/" + name)
		if err == nil && clock.Now().Sub(info.ModTime()) > stale {
			err = scrap(files, trees+"/"+name)
		}
		if err = gone(err); err != nil {
			return err
		}
	}
	return nil
}

// scrap takes out a folder of the cache, and all it holds: each folder in it is made writable first, as kit made it
// read-only. What is gone already is no error.
func scrap(files ports.Files, at string) error {
	info, err := files.Stat(at)
	if err != nil {
		return gone(err)
	}
	if info.IsDir() {
		err = files.Chmod(at, 0o755)
		var names []string
		if err == nil {
			names, err = files.List(at)
		}
		for _, name := range names {
			if err != nil {
				break
			}
			err = scrap(files, at+"/"+name)
		}
		if err = gone(err); err != nil {
			return err
		}
	}
	return gone(files.Remove(at))
}

// gone gives no error where the error is that the file is not there.
func gone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// facts gives what a step of the cache depends on: whether its folder is whole.
func facts(files ports.Files, dir string) (string, error) {
	ready, err := whole(files, dir)
	return fmt.Sprintf("%s whole %v", dir, ready), err
}

// fetch fetches the tree of a pin's file for this platform into the cache, holding the file, the tree, and each
// program to the lock.
type fetch struct {
	d      Desk
	key    string
	f      LockedFile
	format string
	cache  string
}

func (o fetch) Step() plan.Step {
	return plan.Step{System: "cache", Does: "fetch " + o.key + " into the cache, from " + o.f.URL, Undoable: true,
		Hydrates: true}
}

// Facts says whether the tree's folder is whole.
func (o fetch) Facts(context.Context) (string, error) { return facts(o.d.Files, treeOf(o.cache, o.f)) }

// Apply fetches the tree where its folder is not whole, or holds another tree than the lock names, as one changed by
// hand: that one is taken out, and made again.
func (o fetch) Apply(ctx context.Context) error {
	platform := sources.Platform(o.d.Machine.Platform())
	if o.f.Tree == "" {
		return fmt.Errorf("kit.lock holds no digest of %s's tree for %s: kit tools lock locks it again", o.key, platform)
	}
	dir := treeOf(o.cache, o.f)
	ready, err := whole(o.d.Files, dir)
	if err != nil {
		return err
	}
	if ready {
		if nodes, err := treeIn(o.d.Files, dir); err == nil && TreeDigest(nodes) == o.f.Tree {
			return nil
		}
		if err := scrap(o.d.Files, dir); err != nil {
			return err
		}
	}
	body, err := o.d.Downloads.Get(ctx, o.f.URL, fileLimit)
	if err != nil {
		return err
	}
	if got := digestOf(body); got != o.f.Digest {
		return fmt.Errorf("the file downloaded from %s has the digest %s, and kit.lock names %s", o.f.URL, got, o.f.Digest)
	}
	file := path.Base(o.f.URL)
	nodes, bodies, err := Unpack(file, o.format, body)
	if err != nil {
		return err
	}
	if got := TreeDigest(nodes); got != o.f.Tree {
		return fmt.Errorf("the tree of %s has the digest %s, and kit.lock names %s", o.f.URL, got, o.f.Tree)
	}
	for _, name := range slices.Sorted(maps.Keys(o.f.Programs)) {
		p := o.f.Programs[name]
		program, err := programIn(file, nodes, bodies, p.Path)
		if err != nil {
			return err
		}
		if got := digestOf(program); got != p.Digest {
			return fmt.Errorf("%s in %s is not the program kit.lock names: its digest is %s, and kit.lock names %s",
				p.Path, o.f.URL, got, p.Digest)
		}
	}
	return fill(o.d.Files, o.d.Clock, dir, o.f.URL, nodes, bodies)
}

// lockedFile gives the file a pin the lock holds locks for the desk's platform.
func lockedFile(d Desk, r Repo, key string) (LockedFile, error) {
	platform := sources.Platform(d.Machine.Platform())
	f, ok := r.Lock.Pins[key].Files[platform]
	if !ok {
		return LockedFile{}, fmt.Errorf("kit.lock holds no file of %s for %s", key, platform)
	}
	return f, nil
}

// runnable refuses a lock kit can neither fetch nor run from: one of its first shape, which holds no pin kit reads,
// and one in which two pins hold a program of one name.
func runnable(r Repo) error {
	if r.Lock.Version == 1 {
		return fmt.Errorf("kit.lock at %s is of its first shape, keyed by tools' names: kit tools lock makes it again", r.Root)
	}
	if err := oneEach(r.Lock); err != nil {
		return fmt.Errorf("kit.lock at %s: %w", r.Root, err)
	}
	return nil
}

// programNamed gives the program of that name that the lock holds for the desk's platform, and the file whose tree
// holds it.
func programNamed(d Desk, r Repo, name string) (LockedFile, LockedProgram, error) {
	if err := runnable(r); err != nil {
		return LockedFile{}, LockedProgram{}, err
	}
	platform := sources.Platform(d.Machine.Platform())
	for _, key := range slices.Sorted(maps.Keys(r.Lock.Pins)) {
		for _, f := range r.Lock.Pins[key].Files {
			if _, ok := f.Programs[name]; !ok {
				continue
			}
			f, err := lockedFile(d, r, key)
			p, ok := f.Programs[name]
			if err == nil && !ok {
				err = fmt.Errorf("kit.lock holds no program %s of %s for %s", name, key, platform)
			}
			return f, p, err
		}
	}
	return LockedFile{}, LockedProgram{}, fmt.Errorf("kit.lock at %s holds no program %s", r.Root, name)
}

// Fetch plans to fetch every program the lock holds for this platform into the cache; to place a copy of kit at
// .kit/kit, a link in .kit/bin to it for each program, and .kit/env for direnv; and to take out the link of a program
// the lock no longer holds. The links lead into .kit/, not the cache, so a cache that is cleared costs a fetch and
// never a link that leads nowhere. It changes nothing that git sees, so it is hydrated, with no approval.
func Fetch(ctx context.Context, d Desk, r Repo) (plan.Plan, error) {
	if err := Allowed(ctx, d, r); err != nil {
		return plan.Plan{}, err
	}
	if err := runnable(r); err != nil {
		return plan.Plan{}, err
	}
	cache, err := d.Machine.Cache()
	if err != nil {
		return plan.Plan{}, err
	}
	kit, err := d.Machine.Executable()
	var body []byte
	if err == nil {
		body, err = d.Files.Read(kit)
	}
	var placed []string
	if err == nil {
		placed, err = plan.Placed(d.Files, r.Root)
	}
	if err != nil {
		return plan.Plan{}, err
	}
	ops := []plan.Operation{plan.PlaceProgram(d.Files, d.Git, r.Root, "kit", body)}
	programs := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(r.Lock.Pins)) {
		f, err := lockedFile(d, r, key)
		if err != nil {
			return plan.Plan{}, err
		}
		format := r.Lock.Pins[key].Entry.Files[sources.Platform(d.Machine.Platform())].Format
		ops = append(ops, fetch{d, key, f, format, cache})
		for _, name := range slices.Sorted(maps.Keys(f.Programs)) {
			programs[name] = true
			ops = append(ops, plan.Place(d.Files, d.Git, r.Root, "bin/"+name, nil, "../kit"))
		}
	}
	for _, name := range placed {
		if program, ok := strings.CutPrefix(name, "bin/"); ok && !programs[program] {
			ops = append(ops, plan.Unplace(d.Files, d.Git, r.Root, name))
		}
	}
	ops = append(ops, plan.Place(d.Files, d.Git, r.Root, "env", []byte(kitEnv), ""))
	return plan.Plan{Act: "tools fetch", Operations: ops}, nil
}

// checked gives the path of a program in the cache, by its name, fetched where it is not yet, once its digest is the
// one the lock names.
func checked(ctx context.Context, d Desk, r Repo, name string) (string, error) {
	if err := Allowed(ctx, d, r); err != nil {
		return "", err
	}
	f, p, err := programNamed(d, r, name)
	if err != nil {
		return "", err
	}
	cache, err := d.Machine.Cache()
	if err != nil {
		return "", err
	}
	program := programOf(cache, f, p)
	// The stamps are kept with what the person trusts, and not in the cache, which is restored in CI or shared at
	// times: a stamp is the machine's own, of a file in its place.
	state, err := d.Machine.State()
	if err != nil {
		return "", err
	}
	record := state + "/checked/" + hexOf(p.Digest)
	stamp, err := d.Files.Stamp(program)
	if errors.Is(err, fs.ErrNotExist) {
		var p plan.Plan
		if p, err = Fetch(ctx, d, r); err == nil {
			err = plan.Hydrate(ctx, p).Err
		}
		if err != nil {
			return "", err
		}
		stamp, err = d.Files.Stamp(program)
	}
	if err != nil {
		return "", err
	}
	if seen, _ := d.Files.Read(record); string(seen) == stamped(program, stamp) {
		return program, nil
	}
	body, err := d.Files.Read(program)
	if err != nil {
		return "", err
	}
	if got := digestOf(body); got != p.Digest {
		return "", fmt.Errorf("%s is not the program kit.lock names: its digest is %s, and kit.lock names %s. "+
			"Something changed the cache: kit tools fetch makes it again", program, got, p.Digest)
	}
	// The stamp was taken before the program was read, so a change since then makes it another stamp. A stamp that
	// is new is not kept, since a coarse clock can stamp two changes within one tick alike. And kit keeps a stamp
	// only to save the next hash: where it cannot, the next run hashes the program again.
	if d.Clock.Now().Sub(stamp.Changed) >= settled {
		_ = d.Files.Write(record, []byte(stamped(program, stamp)), 0o600)
	}
	return program, nil
}

// settled is how long since a program last changed before kit keeps its stamp, and hashes it no more while the
// stamp holds.
const settled = 2 * time.Second

// stamped is what kit keeps of a program once it holds the digest the lock names: its path, and its stamp.
func stamped(program string, s ports.Stamp) string { return program + "\n" + s.Of + "\n" }

// Path gives the path of a program in the cache, by its name, fetched and checked.
func Path(ctx context.Context, d Desk, r Repo, name string) (string, error) {
	return checked(ctx, d, r, name)
}

// Where gives the folder of the cache that holds the tree of a pin's file for this platform, by the pin's key or by a
// program it puts on the PATH: fetched where it is not yet, and made again where it is not the tree kit.lock names.
// It stays where it is for as long as the lock does not change.
func Where(ctx context.Context, d Desk, r Repo, tool string) (string, error) {
	if err := Allowed(ctx, d, r); err != nil {
		return "", err
	}
	if err := runnable(r); err != nil {
		return "", err
	}
	pin, err := Named(r, tool)
	if err != nil {
		return "", err
	}
	f, err := lockedFile(d, r, pin.Key())
	if err != nil {
		return "", err
	}
	cache, err := d.Machine.Cache()
	if err != nil {
		return "", err
	}
	p, err := Fetch(ctx, d, r)
	if err == nil {
		err = plan.Hydrate(ctx, p).Err
	}
	return treeOf(cache, f), err
}

// RunTool is kit started by a tool's name, through a link in .kit/bin: it holds the program to the lock, and runs it
// in kit's place with the same arguments. The repository is always the one whose .kit/bin holds the link: where kit
// was started by the name alone, that is the first folder on the PATH that holds the name, as the shell found it,
// and never the repository kit happens to run in.
func RunTool(ctx context.Context, d Desk, argv0 string, args []string) error {
	link := argv0
	if !strings.Contains(link, "/") {
		link = ""
		for _, dir := range pathOf(d.Machine.Environ()) {
			if _, err := d.Files.Stat(dir + "/" + argv0); err == nil {
				link = dir + "/" + argv0
				break
			}
		}
	}
	if !path.IsAbs(link) {
		link = path.Join(d.Dir, link)
	}
	bin := path.Dir(link)
	if path.Base(bin) != "bin" || path.Base(path.Dir(bin)) != ".kit" {
		return fmt.Errorf("kit was started as %s, and no .kit/bin on the PATH holds %s", argv0, path.Base(argv0))
	}
	root := path.Dir(path.Dir(bin))
	r, err := openAt(d, root)
	if err != nil {
		return err
	}
	if _, _, err := programNamed(d, r, path.Base(argv0)); err != nil {
		return err
	}
	if r.Common, err = d.Git.Common(root); err != nil {
		return err
	}
	program, err := checked(ctx, d, r, path.Base(argv0))
	if err != nil {
		return err
	}
	return d.Processes.Replace(ports.Cmd{Path: program, Args: args, Env: d.Machine.Environ()})
}

// Exec runs a command in kit's place, with the pinned tools fetched and checked, and first on the PATH. The PATH leads
// straight to the programs, each checked against the lock as Exec starts, through a folder of links the cache keeps
// for this lock: the command, and what it runs, need no trust of their own, so a trust given for this run alone
// reaches them too. Where mise is in use, it runs the command through mise exec, and first says on said what the
// check finds of mise's lock: kit informs, and does not block.
func Exec(ctx context.Context, d Desk, r Repo, argv []string, said io.Writer) error {
	ms, err := Detect(d.Files, r.Root)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(ms, func(m Manager) bool { return m.Name == "mise" }) {
		return throughMise(ctx, d, r, argv, said)
	}
	if err := runnable(r); err != nil {
		return err
	}
	cache, err := d.Machine.Cache()
	if err != nil {
		return err
	}
	run := cache + "/runs/" + hexOf(digestOf(append(r.Lock.JSON(), d.Machine.Platform()...)))
	for _, key := range slices.Sorted(maps.Keys(r.Lock.Pins)) {
		f, err := lockedFile(d, r, key)
		if err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(f.Programs)) {
			program, err := checked(ctx, d, r, name)
			if err == nil {
				err = linked(d.Files, program, run+"/"+name)
			}
			if err != nil {
				return err
			}
		}
	}
	return d.Processes.Replace(ports.Cmd{Path: argv[0], Args: argv[1:], Env: withPath(d.Machine.Environ(), run)})
}

// linked makes path a link to target, where it is not one already.
func linked(files ports.Files, target, path string) error {
	if now, err := files.ReadLink(path); err == nil && now == target {
		return nil
	}
	if err := files.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return files.Link(target, path)
}

// pathOf gives the folders of the PATH an environment holds.
func pathOf(env []string) []string {
	for _, kv := range env {
		if dirs, ok := strings.CutPrefix(kv, "PATH="); ok {
			return strings.Split(dirs, ":")
		}
	}
	return nil
}

// withPath gives an environment with a folder first on its PATH.
func withPath(env []string, dir string) []string {
	env = slices.Clone(env)
	for i, kv := range env {
		if rest, ok := strings.CutPrefix(kv, "PATH="); ok {
			env[i] = "PATH=" + dir + ":" + rest
			return env
		}
	}
	return append(env, "PATH="+dir)
}

// Env gives what a shell reads to have the pinned tools first on its PATH: bash's and zsh's export, or direnv's own
// words.
func Env(shell, root string) (string, error) {
	switch shell {
	case "bash", "zsh":
		return "export PATH=" + quote(root+"/.kit/bin") + ":\"$PATH\"\n", nil
	case "direnv":
		return direnv, nil
	}
	return "", fmt.Errorf("kit env knows bash, zsh, and direnv, and %s is none of them", shell)
}

// quote quotes a word for a shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Listed is one tool a repository's work runs with: where it is pinned, the kind of source kit fetches it from, where
// kit does, and how it stands on this machine.
type Listed struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Where   string `json:"where"` // "kit.yml", "go.mod", or the file of mise's that pins it
	Source  string `json:"source,omitempty"`
	State   string `json:"state"`
}

var goToolchain = regexp.MustCompile(`(?m)^toolchain go(\S+)`)

// Tools lists the tools a repository's work runs with: those kit.yml pins, by their pins' keys, and Go, which go.mod's
// toolchain line pins, sorted by name.
func Tools(d Desk, r Repo) ([]Listed, error) {
	var listed []Listed
	gomod, err := read(d.Files, r.Root+"/go.mod")
	if err != nil {
		return nil, err
	}
	if m := goToolchain.FindSubmatch(gomod); m != nil {
		listed = append(listed, Listed{Name: "go", Version: string(m[1]), Where: "go.mod", State: "Go fetches it, and checks it against its own checksum database"})
	}
	cache, err := d.Machine.Cache()
	if err != nil {
		return nil, err
	}
	names, err := miseFilesIn(d.Files, r.Root)
	for _, config := range miseConfigs(names) {
		var text []byte
		var tools map[string]string
		if text, err = read(d.Files, r.Root+"/"+config); err == nil {
			tools, err = miseTools(config, text)
		}
		if err != nil {
			break
		}
		for name, version := range tools {
			listed = append(listed, Listed{Name: name, Version: version, Where: config, State: "mise fetches it"})
		}
	}
	if err != nil {
		return nil, err
	}
	for _, pin := range r.Pins {
		state := fetchedHere(d, r, cache, pin.Key())
		for _, f := range r.Lock.Pins[pin.Key()].Files {
			if len(f.Confirmed) == 0 {
				state += "; nothing confirmed a file's digest but kit's own download"
				break
			}
		}
		listed = append(listed, Listed{pin.Key(), pin.Version, "kit.yml", r.Sources[pin.Source].Kind(), state})
	}
	slices.SortFunc(listed, func(a, b Listed) int { return strings.Compare(a.Name, b.Name) })
	return listed, nil
}

// fetchedHere says how a pin's programs stand in this machine's cache: each fetched and holding its digest, or not.
func fetchedHere(d Desk, r Repo, cache, key string) string {
	if _, ok := r.Lock.Pins[key]; !ok {
		return "kit.lock holds none of it: kit tools lock locks it"
	}
	f, err := lockedFile(d, r, key)
	if err != nil {
		return strings.Replace(err.Error(), "of "+key+" ", "of it ", 1)
	}
	for _, name := range slices.Sorted(maps.Keys(f.Programs)) {
		body, err := d.Files.Read(programOf(cache, f, f.Programs[name]))
		switch {
		case err != nil:
			return "not fetched here"
		case digestOf(body) != f.Programs[name].Digest:
			return "fetched here, and not what kit.lock names"
		}
	}
	return "fetched here, and its programs checked"
}
