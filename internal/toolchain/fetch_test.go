package toolchain

import (
	"errors"
	"io/fs"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/plan"
)

// pinned gives a desk on linux/amd64 whose repository at /r pins shellcheck 0.11.0, locked, with kit itself at
// /usr/bin/kit.
func pinned(t *testing.T) Desk {
	t.Helper()
	d := desk(t)
	d.Machine = &fake.Machine{OS: "linux", Arch: "amd64", CacheDir: "/cache/kit", StateDir: "/state/kit", Kit: "/usr/bin/kit",
		Env: []string{"HOME=/home/a", "PATH=/usr/bin"}}
	d.Processes = &fake.Processes{}
	d.Once = true // these tests are of fetching and running; trust's own are in trust_test.go
	d.Files.Write("/usr/bin/kit", []byte("kit itself"), 0o755)
	p, _, err := Add(ctx, d, open(t, d), "kit:shellcheck@0.11.0", false)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, d, p)
	return d
}

func hydrate(t *testing.T, d Desk) {
	t.Helper()
	p, err := Fetch(ctx, d, open(t, d))
	if err != nil {
		t.Fatalf("Fetch gave the error %v", err)
	}
	if r := plan.Hydrate(ctx, p); r.Err != nil {
		t.Fatalf("hydrating the fetch gave the error %v", r.Err)
	}
}

// treeDir gives the folder of the cache that holds shellcheck's tree for linux/amd64.
func treeDir(t *testing.T, d Desk) string {
	t.Helper()
	f := open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	return "/cache/kit/trees/" + strings.TrimPrefix(f.Tree, "sha256:")
}

// program gives where the cache keeps shellcheck's program for linux/amd64: in its tree, at its path there.
func program(t *testing.T, d Desk) string {
	t.Helper()
	return treeDir(t, d) + "/shellcheck-v0.11.0/shellcheck"
}

func TestFetchMakesTheTreeReadOnlyAndNamesItForItsDigest(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	got, err := d.Files.Read(program(t, d))
	if err != nil || string(got) != "shellcheck 0.11.0 for linux/amd64" {
		t.Errorf("the cache holds %q, %v; want shellcheck's program", got, err)
	}
	if got, err := d.Files.Read(treeDir(t, d) + "/shellcheck-v0.11.0/README.txt"); err != nil || string(got) != "read me" {
		t.Errorf("the cache holds %q, %v; want the whole tree, and not the program alone", got, err)
	}
	// The test's archives give each file the mode 0755.
	for at, want := range map[string]fs.FileMode{program(t, d): 0o555, treeDir(t, d) + "/shellcheck-v0.11.0/README.txt": 0o555,
		treeDir(t, d) + "/shellcheck-v0.11.0": fs.ModeDir | 0o555, treeDir(t, d): fs.ModeDir | 0o555} {
		if info, _ := d.Files.Stat(at); info.Mode() != want {
			t.Errorf("%s is %v; want %v", at, info.Mode(), want)
		}
	}
	nodes, err := treeIn(d.Files, treeDir(t, d))
	if f := open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"]; err != nil || TreeDigest(nodes) != f.Tree {
		t.Errorf("the tree in the cache has the digest %s, %v; want %s, as its folder is named", TreeDigest(nodes), err, f.Tree)
	}
	for _, p := range d.Files.(*fake.Files).Paths() {
		if strings.Contains(p, ".part") {
			t.Errorf("a fetch left %s behind", p)
		}
	}
}

func TestFetchMakesAgainATreeChangedByHand(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	files := d.Files.(*fake.Files)
	readme := treeDir(t, d) + "/shellcheck-v0.11.0/README.txt"
	files.Chmod(treeDir(t, d)+"/shellcheck-v0.11.0", 0o755)
	files.Chmod(readme, 0o644)
	files.Write(readme, []byte("changed by hand"), 0o644)
	files.Write(treeDir(t, d)+"/shellcheck-v0.11.0/added", []byte("added by hand"), 0o644)
	hydrate(t, d)
	if got, _ := files.Read(readme); string(got) != "read me" {
		t.Errorf("the tree changed by hand holds %q; want it made again", got)
	}
	if _, err := files.Stat(treeDir(t, d) + "/shellcheck-v0.11.0/added"); err == nil {
		t.Error("a file added to the tree by hand is still there")
	}
	if info, _ := files.Stat(readme); info.Mode().Perm()&0o222 != 0 {
		t.Errorf("the tree made again holds %v; want it read-only", info.Mode())
	}
	// A tree changed by hand is not taken as whole where kit cannot make it again.
	files.Chmod(treeDir(t, d)+"/shellcheck-v0.11.0", 0o755)
	files.Chmod(readme, 0o644)
	files.Write(readme, []byte("changed by hand"), 0o644)
	files.Fail["remove "+readme] = errors.New("broken")
	p, _ := Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || r.Err.Error() != "broken" {
		t.Errorf("hydrating a fetch that cannot take out a changed tree gave %v", r.Err)
	}
	if _, err := files.Stat(program(t, d)); err != nil {
		t.Errorf("a fetch that could not take out a file of the tree went on to take out the next: %v", err)
	}
	delete(files.Fail, "remove "+readme)
	d.Downloads = failingDownloads{}
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.Contains(r.Err.Error(), "offline") {
		t.Errorf("hydrating a fetch of a changed tree with the forge away gave %v", r.Err)
	}
}

func TestFetchMakesAgainAPartLeftByAStoppedFetch(t *testing.T) {
	d := pinned(t)
	dir := treeDir(t, d)
	d.Files.Write(dir+".part/shellcheck", []byte("half"), 0o644)
	hydrate(t, d)
	if got, _ := d.Files.Read(program(t, d)); string(got) != "shellcheck 0.11.0 for linux/amd64" {
		t.Errorf("the cache holds %q; want the whole program", got)
	}
	// Whole, it is not fetched again: the forge could be gone.
	d.Downloads = failingDownloads{}
	hydrate(t, d)
}

func TestFetchTakesOutOnlyThePartsOfFetchesThatStopped(t *testing.T) {
	d := pinned(t)
	dir := treeDir(t, d)
	files := d.Files.(*fake.Files)
	files.Now = now.Add(-2 * time.Hour)
	files.Write("/cache/kit/trees/0000.part-old/d/x", []byte("half"), 0o555)
	files.Chmod("/cache/kit/trees/0000.part-old/d", 0o555)
	files.Chmod("/cache/kit/trees/0000.part-old", 0o555)
	files.Now = now.Add(-time.Minute)
	files.Write(dir+".part-live/shellcheck", []byte("half"), 0o555)
	files.Write("/cache/kit/trees/other/x", []byte("whole"), 0o555)
	hydrate(t, d)
	for path, want := range map[string]bool{"/cache/kit/trees/0000.part-old": false, dir + ".part-live/shellcheck": true,
		"/cache/kit/trees/other/x": true, program(t, d): true} {
		if _, err := files.Stat(path); (err == nil) != want {
			t.Errorf("after the fetch, %s is there: %v; want %v", path, err == nil, want)
		}
	}
}

// racing is a machine's files where another fetch of the same tool names the folder just before this one does.
type racing struct {
	*fake.Files
	dir string
}

func (r racing) Rename(from, to string) error {
	if to == r.dir {
		r.Files.Write(to+"/shellcheck-v0.11.0/shellcheck", []byte("from the other fetch"), 0o555)
	}
	return r.Files.Rename(from, to)
}

func TestTwoFetchesAtOnceKeepTheFolderTheFirstNamed(t *testing.T) {
	d := pinned(t)
	dir := treeDir(t, d)
	files := d.Files.(*fake.Files)
	d.Files = racing{files, dir}
	hydrate(t, d)
	if got, _ := files.Read(program(t, d)); string(got) != "from the other fetch" {
		t.Errorf("the cache holds %q; want the folder the other fetch named", got)
	}
	for _, p := range files.Paths() {
		if strings.Contains(p, ".part") {
			t.Errorf("the fetch that came second left %s behind", p)
		}
	}
}

func TestFetchPlacesKitInKitsFolderAndLinksToIt(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	if got, _ := d.Files.ReadLink("/r/.kit/bin/shellcheck"); got != "../kit" {
		t.Errorf(".kit/bin/shellcheck leads to %q; want ../kit", got)
	}
	if got, _ := d.Files.Read("/r/.kit/kit"); string(got) != "kit itself" {
		t.Errorf(".kit/kit holds %q", got)
	}
	if info, _ := d.Files.Stat("/r/.kit/kit"); info.Mode().Perm() != 0o555 {
		t.Errorf(".kit/kit is %v; want read-only and runnable", info.Mode())
	}
	// The kit that placed the link may go, as bin/gate's build does: the link leads to the copy in .kit/, which stays.
	d.Files.Remove("/usr/bin/kit")
	if got, _ := d.Files.Read("/r/.kit/bin/shellcheck"); string(got) != "kit itself" {
		t.Errorf("through the link, the files hold %q; want kit", got)
	}
	if env, _ := d.Files.Read("/r/.kit/env"); string(env) != "PATH_add bin\nwatch_file ../kit.yml ../kit.lock\n" {
		t.Errorf(".kit/env holds %q", env)
	}
}

func TestALinkStillLeadsToKitOnceTheCacheIsCleared(t *testing.T) {
	// The design says a deleted cache only means kit fetches again: the link leads to kit, which fetches.
	d := pinned(t)
	hydrate(t, d)
	if err := scrap(d.Files, treeDir(t, d)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Files.Read("/r/.kit/bin/shellcheck"); string(got) != "kit itself" {
		t.Errorf("with the cache cleared, the link leads to %q; want kit", got)
	}
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err != nil {
		t.Errorf("with the cache cleared, RunTool gave %v; want it to fetch again", err)
	}
}

func TestEachProgramOfATreeIsInIt(t *testing.T) {
	// Two programs of one tree are each at their own path in it, those of the same bytes too, as python3 and python.
	d := pinned(t)
	lock := open(t, d).Lock
	f := lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	f.Programs["readme"] = LockedProgram{"shellcheck-v0.11.0/README.txt", digestOf([]byte("read me"))}
	f.Programs["sc"] = f.Programs["shellcheck"]
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	hydrate(t, d)
	for name, want := range map[string]string{"shellcheck": program(t, d), "sc": program(t, d),
		"readme": treeDir(t, d) + "/shellcheck-v0.11.0/README.txt"} {
		if got, err := Path(ctx, d, open(t, d), name); err != nil || got != want {
			t.Errorf("Path(%s) = %q, %v; want %q", name, got, err, want)
		}
		if got, _ := d.Files.ReadLink("/r/.kit/bin/" + name); got != "../kit" {
			t.Errorf(".kit/bin/%s leads to %q; want ../kit", name, got)
		}
	}
	// Fetched again, the tree is whole already, and the forge is not asked.
	d.Downloads = failingDownloads{}
	hydrate(t, d)
}

func TestFetchTakesOutTheLinkOfAToolNoLongerPinned(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	d.Files.Write("/r/kit.lock", []byte("{\"version\": 2, \"pins\": {}}\n"), 0o644)
	hydrate(t, d)
	if _, err := d.Files.Stat("/r/.kit/bin/shellcheck"); err == nil {
		t.Error("the link of a tool no longer pinned is still there")
	}
	if ignore, _ := d.Files.Read("/r/.kit/.gitignore"); strings.Contains(string(ignore), "bin/shellcheck") {
		t.Errorf(".kit/.gitignore still names it: %q", ignore)
	}
	d.Files.(*fake.Files).Fail["read /r/.kit/.gitignore"] = errors.New("broken")
	if _, err := Fetch(ctx, d, open(t, d)); err == nil {
		t.Error("Fetch with .kit/.gitignore unreadable gave no error")
	}
}

func TestFetchRefusesADownloadThatIsNotWhatTheLockNames(t *testing.T) {
	d := pinned(t)
	f := open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	d.Downloads.(*forge).files[f.URL] = []byte("other bytes")
	p, _ := Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.Contains(r.Err.Error(), "kit.lock names "+f.Digest) {
		t.Errorf("hydrating the fetch gave %v; want one that names the lock's digest", r.Err)
	}
	other := tgz(t, map[string]string{"shellcheck-v0.11.0/shellcheck": "another program"})
	d.Downloads.(*forge).files[f.URL] = other
	lock := open(t, d).Lock
	l := lock.Pins["kit:shellcheck"]
	f.Digest = digestOf(other)
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	nodes, _, _ := Unpack("a.tar.gz", "tar.gz", other)
	if r := plan.Hydrate(ctx, p); r.Err == nil || r.Err.Error() != "the tree of "+f.URL+" has the digest "+TreeDigest(nodes)+
		", and kit.lock names "+f.Tree {
		t.Errorf("hydrating the fetch gave %v; want one that says the tree is not the lock's", r.Err)
	}
	f.Tree = TreeDigest(nodes)
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.Contains(r.Err.Error(), "is not the program kit.lock names") {
		t.Errorf("hydrating the fetch gave %v; want one that says the program is not the lock's", r.Err)
	}
	f.Programs["shellcheck"] = LockedProgram{"elsewhere", digestOf([]byte("another program"))}
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || r.Err.Error() != path.Base(f.URL)+" holds no elsewhere" {
		t.Errorf("hydrating the fetch of a program the tree does not hold gave %v", r.Err)
	}
	f.Tree = ""
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil ||
		r.Err.Error() != "kit.lock holds no digest of kit:shellcheck's tree for linux/amd64: kit tools lock locks it again" {
		t.Errorf("hydrating the fetch of a lock with no tree's digest gave %v", r.Err)
	}
	f.Tree = TreeDigest(nodes)
	// A file whose digest is the lock's, and that is no archive, as a lock written by hand could name.
	d.Downloads.(*forge).files[f.URL] = []byte("no archive")
	f.Digest = digestOf([]byte("no archive"))
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil {
		t.Error("hydrating the fetch of a file that is no archive gave no error")
	}
}

func TestFetchSaysWhatStandsInItsWay(t *testing.T) {
	d := pinned(t)
	d.Machine.(*fake.Machine).Arch = "riscv64"
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), "holds no file of kit:shellcheck for linux/riscv64") {
		t.Errorf("Fetch on a platform the lock does not cover gave %v", err)
	}
	d.Machine.(*fake.Machine).Arch = "amd64"
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || err.Error() != "no home" {
		t.Errorf("Fetch with no cache gave %v", err)
	}
	d.Machine.(*fake.Machine).Err = nil
	d.Files.(*fake.Files).Fail["read /usr/bin/kit"] = errors.New("broken")
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || err.Error() != "broken" {
		t.Errorf("Fetch with kit unreadable gave %v", err)
	}
	delete(d.Files.(*fake.Files).Fail, "read /usr/bin/kit")
	for _, act := range []string{"write", "rename", "remove", "list", "stat", "chmod"} {
		e := pinned(t)
		dir := treeDir(t, e)
		e.Files.Write(dir+".part/shellcheck", []byte("half"), 0o644)
		target := map[string]string{"write": dir + ".part-*", "rename": dir + ".part-*", "remove": dir + ".part/shellcheck",
			"list": "/cache/kit/trees", "stat": dir + ".part", "chmod": dir + ".part-*"}[act]
		e.Files.(*fake.Files).Fail[act+" "+target] = errors.New("broken")
		p, _ := Fetch(ctx, e, open(t, e))
		if r := plan.Hydrate(ctx, p); r.Err == nil {
			t.Errorf("with %s failing, hydrating the fetch gave no error", act)
		}
		if act != "rename" {
			continue
		}
		for _, p := range e.Files.(*fake.Files).Paths() {
			if strings.Contains(p, ".part-") {
				t.Errorf("a fetch that could not name its folder left %s behind", p)
			}
		}
	}
	e := pinned(t)
	e.Files = rigid{e.Files.(*fake.Files)}
	p, _ := Fetch(ctx, e, open(t, e))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.HasPrefix(r.Err.Error(), "a folder is rigid") {
		t.Errorf("with no folder's mode to be changed, hydrating the fetch gave %v", r.Err)
	}
	e = pinned(t)
	e.Files.(*fake.Files).Fail["stat "+treeDir(t, e)] = errors.New("broken")
	p, _ = Fetch(ctx, e, open(t, e))
	if r := plan.Hydrate(ctx, p); r.Err == nil {
		t.Error("with the cache unreadable, hydrating the fetch gave no error")
	}
	e = pinned(t)
	e.Downloads = failingDownloads{}
	p, _ = Fetch(ctx, e, open(t, e))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.Contains(r.Err.Error(), "offline") {
		t.Errorf("with the forge away, hydrating the fetch gave %v", r.Err)
	}
}

func TestFetchLaysOutALinkOfTheTree(t *testing.T) {
	// node's npm is a link in its tree to a script: the link is laid out as it is, and the program it leads to is
	// the one held to the lock.
	d := pinned(t)
	lock := open(t, d).Lock
	l := lock.Pins["kit:shellcheck"]
	f := l.Files["linux/amd64"]
	body := pack(t, "tgz", aTree...)
	d.Downloads.(*forge).files[f.URL] = body
	nodes, _, _ := Unpack("a.tgz", "tgz", body)
	f.Digest, f.Tree = digestOf(body), TreeDigest(nodes)
	f.Programs = map[string]LockedProgram{"shellcheck": {"d/bin/prog", digestOf([]byte("program"))}}
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	hydrate(t, d)
	tree := "/cache/kit/trees/" + hexOf(f.Tree)
	if got, err := d.Files.ReadLink(tree + "/d/bin/prog"); err != nil || got != "../prog" {
		t.Errorf("the tree's link leads to %q, %v; want ../prog", got, err)
	}
	if got, err := Path(ctx, d, open(t, d), "shellcheck"); err != nil || got != tree+"/d/bin/prog" {
		t.Errorf("Path = %q, %v; want the link in the tree", got, err)
	}
	// Whole, with its link, the tree is not fetched again.
	d.Downloads = failingDownloads{}
	hydrate(t, d)
}

// lossy is a machine's files that keep nothing written to one path, as a file system that takes two names for one
// keeps one file of the two.
type lossy struct {
	*fake.Files
	at string
}

func (l lossy) Write(name string, data []byte, perm fs.FileMode) error {
	if strings.HasSuffix(name, l.at) {
		return nil
	}
	return l.Files.Write(name, data, perm)
}

func (l lossy) Chmod(name string, perm fs.FileMode) error {
	if strings.HasSuffix(name, l.at) {
		return nil
	}
	return l.Files.Chmod(name, perm)
}

// rigid is a machine's files that change the mode of no folder.
type rigid struct{ *fake.Files }

func (r rigid) Chmod(name string, perm fs.FileMode) error {
	if info, err := r.Stat(name); err == nil && info.IsDir() {
		return errors.New("a folder is rigid")
	}
	return r.Files.Chmod(name, perm)
}

func TestFetchRefusesATreeTheCacheDoesNotHoldAsItWasLaidOut(t *testing.T) {
	d := pinned(t)
	files := d.Files.(*fake.Files)
	d.Files = lossy{files, "/README.txt"}
	p, _ := Fetch(ctx, d, open(t, d))
	f := open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.HasPrefix(r.Err.Error(), "kit laid out the tree of "+f.URL+
		" in the cache, and the cache holds another: its digest is sha256:") {
		t.Errorf("hydrating a fetch whose tree the cache does not keep gave %v", r.Err)
	}
	for _, p := range files.Paths() {
		if strings.HasPrefix(p, "/cache/kit/trees/") {
			t.Errorf("a fetch whose tree the cache does not keep left %s", p)
		}
	}
}

func TestFetchLaysOutTheTreesModesWhateverTheUmask(t *testing.T) {
	d := pinned(t)
	d.Files.(*fake.Files).Umask = 0o077
	hydrate(t, d)
	for at, want := range map[string]fs.FileMode{program(t, d): 0o555, treeDir(t, d): fs.ModeDir | 0o555} {
		if info, _ := d.Files.Stat(at); info.Mode() != want {
			t.Errorf("under the umask 077, %s is %v; want %v", at, info.Mode(), want)
		}
	}
}

func TestATreeWhoseNameTheDigestCannotHoldIsMadeAgain(t *testing.T) {
	// A newline in a link's target would let a line of the digest stand for another: kit takes it for no tree.
	d := pinned(t)
	hydrate(t, d)
	files := d.Files.(*fake.Files)
	files.Chmod(treeDir(t, d), 0o755)
	files.Link("x\nfile 0555 0 y", treeDir(t, d)+"/a")
	if _, err := treeIn(files, treeDir(t, d)); err == nil || err.Error() != treeDir(t, d)+"/a leads to \"x\\nfile 0555 0 y\", "+
		"a name kit's digest of a tree cannot hold" {
		t.Errorf("treeIn of a link to a name with a newline gave %v", err)
	}
	files.Write(treeDir(t, d)+"/b -> c", nil, 0o444)
	files.Remove(treeDir(t, d) + "/a")
	if _, err := treeIn(files, treeDir(t, d)); err == nil || err.Error() != treeDir(t, d)+" holds \"b -> c\", "+
		"a name kit's digest of a tree cannot hold" {
		t.Errorf("treeIn of a name with an arrow gave %v", err)
	}
	hydrate(t, d)
	if _, err := files.Stat(treeDir(t, d) + "/b -> c"); err == nil {
		t.Error("a tree that held a name its digest cannot hold was not made again")
	}
}

func TestFetchLaysOutEachFileBeforeAnyLink(t *testing.T) {
	// A file is never written where a link of the same tree already is, so no file goes through a link.
	d := pinned(t)
	var order []string
	files := d.Files.(*fake.Files)
	d.Files = recording{files, &order}
	nodes := []Node{{Path: "a", Mode: fs.ModeSymlink, Link: "z"}, {Path: "z", Mode: 0o444, Digest: digestOf(nil)}}
	if err := lay(d.Files, "/t", nodes, map[string][]byte{"z": nil}); err != nil || strings.Join(order, " ") != "write /t/z link /t/a" {
		t.Errorf("lay gave %v, and did %q; want the file written before the link", err, order)
	}
}

// recording is a machine's files that note each write and link, in order.
type recording struct {
	*fake.Files
	order *[]string
}

func (r recording) Write(name string, data []byte, perm fs.FileMode) error {
	*r.order = append(*r.order, "write "+name)
	return r.Files.Write(name, data, perm)
}

func (r recording) Link(target, name string) error {
	*r.order = append(*r.order, "link "+name)
	return r.Files.Link(target, name)
}

// piped is a machine's files where what is at one path is a named pipe, which kit reads nothing of.
type piped struct {
	*fake.Files
	at string
}

func (p piped) Stat(name string) (fs.FileInfo, error) {
	info, err := p.Files.Stat(name)
	if name == p.at {
		return pipeInfo{info}, err
	}
	return info, err
}

type pipeInfo struct{ fs.FileInfo }

func (pipeInfo) Mode() fs.FileMode { return fs.ModeNamedPipe | 0o644 }

func TestATreeThatCannotBeCheckedIsMadeAgain(t *testing.T) {
	// A file kit cannot read is no tree it can check: it makes the tree again, which needs the forge.
	for _, c := range []struct {
		act, at, want string
	}{
		{"read", "/shellcheck-v0.11.0/README.txt", "offline"},
		{"stat", "/shellcheck-v0.11.0", "broken"},
		{"list", "/shellcheck-v0.11.0", "broken"},
	} {
		d := pinned(t)
		hydrate(t, d)
		d.Files.(*fake.Files).Fail[c.act+" "+treeDir(t, d)+c.at] = errors.New("broken")
		d.Downloads = failingDownloads{}
		p, _ := Fetch(ctx, d, open(t, d))
		if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.HasSuffix(r.Err.Error(), c.want) {
			t.Errorf("with %s of %s failing, hydrating the fetch gave %v; want %q", c.act, c.at, r.Err, c.want)
		}
	}
	d := pinned(t)
	hydrate(t, d)
	files := d.Files.(*fake.Files)
	d.Files = piped{files, program(t, d)}
	if _, err := treeIn(d.Files, treeDir(t, d)); err == nil || err.Error() != program(t, d)+" is neither a file, a link, nor a folder" {
		t.Errorf("treeIn of a tree that holds a named pipe gave %v", err)
	}
	// A tree kit cannot tell is whole, as Apply finds it after the plan was made, is not fetched.
	p, _ := Fetch(ctx, d, open(t, d))
	files.Fail["stat "+treeDir(t, d)] = errors.New("broken")
	if err := p.Operations[1].Apply(ctx); err == nil || err.Error() != "broken" {
		t.Errorf("a fetch's Apply that cannot stat the tree gave %v", err)
	}
}

func TestRunToolRunsTheProgramWithTheSameArguments(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", []string{"--version"}); err != nil {
		t.Fatalf("RunTool gave the error %v", err)
	}
	got := d.Processes.(*fake.Processes).Replaced
	if len(got) != 1 || got[0].Path != program(t, d) || !reflect.DeepEqual(got[0].Args, []string{"--version"}) ||
		!reflect.DeepEqual(got[0].Env, []string{"HOME=/home/a", "PATH=/usr/bin"}) {
		t.Errorf("RunTool ran %+v; want shellcheck, with --version", got)
	}
}

func TestRunToolSaysAProgramItCannotRead(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	d.Files.(*fake.Files).Fail["read "+program(t, d)] = errors.New("broken")
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || err.Error() != "broken" {
		t.Errorf("RunTool gave %v; want broken", err)
	}
}

func TestRunToolByItsNameAloneIsTheToolOfTheBinThePathFindsFirst(t *testing.T) {
	// A shell started kit by the name alone: the tool is the one in the first .kit/bin on the PATH that holds the
	// name, as the shell found it, and never the one of the repository kit happens to run in.
	d := pinned(t)
	hydrate(t, d)
	want := program(t, d)
	d.Dir = "/elsewhere"
	d.Machine.(*fake.Machine).Env = []string{"PATH=/usr/bin:/r/.kit/bin"}
	if err := RunTool(ctx, d, "shellcheck", nil); err != nil {
		t.Fatalf("RunTool gave the error %v", err)
	}
	if got := d.Processes.(*fake.Processes).Replaced[0].Path; got != want {
		t.Errorf("RunTool ran %s", got)
	}
	for _, env := range [][]string{{"PATH=/usr/bin"}, {"HOME=/home/a"}} {
		d.Machine.(*fake.Machine).Env = env
		if err := RunTool(ctx, d, "shellcheck", nil); err == nil || !strings.Contains(err.Error(), "no .kit/bin on the PATH holds shellcheck") {
			t.Errorf("RunTool with %q gave %v", env, err)
		}
	}
}

func TestRunToolFetchesWhatIsNotFetchedYet(t *testing.T) {
	d := pinned(t)
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err != nil {
		t.Fatalf("RunTool gave the error %v", err)
	}
	if _, err := d.Files.Read(program(t, d)); err != nil {
		t.Errorf("RunTool did not fetch: %v", err)
	}
}

func TestRunChecksTheProgramsOwnDigest(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	d.Files.(*fake.Files).Chmod(program(t, d), 0o755)
	d.Files.Write(program(t, d), []byte("changed in the cache"), 0o755)
	err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil)
	if err == nil || err.Error() != program(t, d)+" is not the program kit.lock names: its digest is "+
		digestOf([]byte("changed in the cache"))+", and kit.lock names "+
		open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"].Programs["shellcheck"].Digest+
		". Something changed the cache: kit tools fetch makes it again" {
		t.Errorf("RunTool gave %v; want a refusal", err)
	}
	if len(d.Processes.(*fake.Processes).Replaced) != 0 {
		t.Error("RunTool ran a program whose digest differs")
	}
}

func TestRunToolSaysWhatStandsInItsWay(t *testing.T) {
	d := pinned(t)
	for _, c := range []struct {
		argv0, want string
	}{
		{"/r/.kit/bin/lychee", "holds no program lychee"},
		{"/elsewhere/.kit/bin/shellcheck", "/elsewhere"},
	} {
		if err := RunTool(ctx, d, c.argv0, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("RunTool(%s) gave %v; want %q", c.argv0, err, c.want)
		}
	}
	d.Machine.(*fake.Machine).Arch = "riscv64"
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || !strings.Contains(err.Error(), "linux/riscv64") {
		t.Errorf("RunTool on a platform the lock does not cover gave %v", err)
	}
	d.Machine.(*fake.Machine).Arch = "amd64"
	d.Downloads = failingDownloads{}
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("RunTool with nothing fetched and the forge away gave %v", err)
	}
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil {
		t.Error("RunTool with no cache gave no error")
	}
	d.Machine.(*fake.Machine).Err = nil
	d.Files.Write("/r/kit.lock", []byte("{\"version\": 2, \"pins\": 1}\n"), 0o644)
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || !strings.HasPrefix(err.Error(), "kit.lock:") {
		t.Errorf("RunTool with a broken lock gave %v", err)
	}
	d.Files.Write("/r/kit.lock", []byte("{\"tools\": {}}\n"), 0o644)
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil ||
		err.Error() != "kit.lock at /r is of its first shape, keyed by tools' names: kit tools lock makes it again" {
		t.Errorf("RunTool with a lock of the first shape gave %v", err)
	}
	d.Files.Write("/r/kit.lock", open(t, pinned(t)).Lock.JSON(), 0o644)
	d.Git = &fake.Git{Err: errors.New("not a clone")}
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err == nil || err.Error() != "not a clone" {
		t.Errorf("RunTool with no clone at the link gave %v", err)
	}
}

func TestRunToolFindsTheRootFromAPathRelativeToWhereKitRuns(t *testing.T) {
	d := pinned(t)
	d.Dir = "/r/sub"
	hydrate(t, d)
	if err := RunTool(ctx, d, "../.kit/bin/shellcheck", nil); err != nil {
		t.Errorf("RunTool by a relative path gave %v", err)
	}
	if _, err := d.Files.Stat("/r/.kit"); errors.Is(err, fs.ErrNotExist) {
		t.Error("nothing was placed")
	}
}

func TestEnvPrintsWhatEachShellReads(t *testing.T) {
	for shell, want := range map[string]string{
		"bash":   "export PATH='/r/my repo/.kit/bin':\"$PATH\"\n",
		"zsh":    "export PATH='/r/my repo/.kit/bin':\"$PATH\"\n",
		"direnv": "PATH_add .kit/bin\nwatch_file kit.yml kit.lock\n",
	} {
		if got, err := Env(shell, "/r/my repo"); got != want || err != nil {
			t.Errorf("Env(%s) = %q, %v; want %q", shell, got, err, want)
		}
	}
	if got, _ := Env("bash", "/r/it's"); got != "export PATH='/r/it'\\''s/.kit/bin':\"$PATH\"\n" {
		t.Errorf("Env of a root with a quote = %q", got)
	}
	if _, err := Env("fish", "/r"); err == nil || !strings.Contains(err.Error(), "bash, zsh, and direnv") {
		t.Errorf("Env(fish) gave %v", err)
	}
}

func TestExecRunsTheCommandWithThePinnedToolsFirstOnThePath(t *testing.T) {
	d := pinned(t)
	if err := Exec(ctx, d, open(t, d), []string{"shellcheck", "x.sh"}, nil); err != nil {
		t.Fatalf("Exec gave the error %v", err)
	}
	got := d.Processes.(*fake.Processes).Replaced[0]
	path := strings.TrimPrefix(got.Env[1], "PATH=")
	run := strings.Split(path, ":")[0]
	if got.Path != "shellcheck" || !reflect.DeepEqual(got.Args, []string{"x.sh"}) || got.Env[0] != "HOME=/home/a" ||
		!strings.HasPrefix(run, "/cache/kit/runs/") || !strings.HasSuffix(path, ":/usr/bin") {
		t.Errorf("Exec ran %+v", got)
	}
	// The PATH leads straight to the checked program, so what the command runs needs no trust of its own.
	if target, _ := d.Files.ReadLink(run + "/shellcheck"); target != program(t, d) {
		t.Errorf("%s/shellcheck leads to %q; want the program", run, target)
	}
	Exec(ctx, d, open(t, d), []string{"x"}, nil)
	d.Machine.(*fake.Machine).Env = []string{"HOME=/home/a"}
	Exec(ctx, d, open(t, d), []string{"x"}, nil)
	if got := d.Processes.(*fake.Processes).Replaced[2].Env; !reflect.DeepEqual(got, []string{"HOME=/home/a", "PATH=" + run}) {
		t.Errorf("Exec with no PATH set ran with %q", got)
	}
	d.Files.Remove(run + "/shellcheck")
	d.Files.Write(run+"/shellcheck", []byte("not a link"), 0o644)
	d.Files.(*fake.Files).Fail["remove "+run+"/shellcheck"] = errors.New("broken")
	if err := Exec(ctx, d, open(t, d), []string{"x"}, nil); err == nil {
		t.Error("Exec that cannot make its link gave no error")
	}
	d.Machine.(*fake.Machine).Arch = "riscv64"
	if err := Exec(ctx, d, open(t, d), []string{"x"}, nil); err == nil || !strings.Contains(err.Error(), "linux/riscv64") {
		t.Errorf("Exec on a platform the lock does not cover gave %v", err)
	}
	d.Machine.(*fake.Machine).Arch = "amd64"
	d.Downloads = failingDownloads{}
	d.Files = fake.NewFiles()
	d.Files.Write("/usr/bin/kit", []byte("kit"), 0o755)
	d.Files.Write("/r/kit.lock", open(t, pinned(t)).Lock.JSON(), 0o644)
	if err := Exec(ctx, d, open(t, d), []string{"x"}, nil); err == nil {
		t.Error("Exec with nothing fetched and the forge away gave no error")
	}
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if err := Exec(ctx, d, open(t, d), []string{"x"}, nil); err == nil {
		t.Error("Exec with no cache gave no error")
	}
}

func TestToolsListsEachPinWithItsSource(t *testing.T) {
	d := pinned(t)
	d.Files.Write("/r/go.mod", []byte("module x\n\ngo 1.27\n\ntoolchain go1.27.4\n"), 0o644)
	got, err := Tools(d, open(t, d))
	want := []Listed{
		{Name: "go", Version: "1.27.4", Where: "go.mod", State: "Go fetches it, and checks it against its own checksum database"},
		{Name: "kit:shellcheck", Version: "0.11.0", Where: "kit.yml", Source: "kit", State: "not fetched here"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Tools = %+v, %v; want %+v", got, err, want)
	}
	hydrate(t, d)
	if got, _ := Tools(d, open(t, d)); got[1].State != "fetched here, and its programs checked" {
		t.Errorf("Tools gave %+v; want shellcheck fetched", got[1])
	}
	d.Files.(*fake.Files).Chmod(program(t, d), 0o755)
	d.Files.Write(program(t, d), []byte("changed"), 0o755)
	if got, _ := Tools(d, open(t, d)); got[1].State != "fetched here, and not what kit.lock names" {
		t.Errorf("Tools gave %+v; want shellcheck not what the lock names", got[1])
	}
	lock := open(t, d).Lock
	l := lock.Pins["kit:shellcheck"]
	f := l.Files["darwin/arm64"]
	f.Confirmed = []string{}
	l.Files["darwin/arm64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	if got, _ := Tools(d, open(t, d)); !strings.HasSuffix(got[1].State, "; nothing confirmed a file's digest but kit's own download") {
		t.Errorf("Tools gave %+v; want it to say nothing confirmed a file", got[1])
	}
	d.Files.Write("/r/kit.lock", []byte("{\"version\": 2, \"pins\": {}}\n"), 0o644)
	if got, _ := Tools(d, open(t, d)); got[1].State != "kit.lock holds none of it: kit tools lock locks it" {
		t.Errorf("Tools of a pin the lock does not hold gave %+v", got[1])
	}
	d.Files.Write("/r/kit.lock", open(t, pinned(t)).Lock.JSON(), 0o644)
	d.Files.Write("/r/go.mod", []byte("module x\n\ngo 1.27\n"), 0o644)
	d.Machine.(*fake.Machine).Arch = "riscv64"
	got, _ = Tools(d, open(t, d))
	if len(got) != 1 || got[0].State != "kit.lock holds no file of it for linux/riscv64" {
		t.Errorf("Tools gave %+v", got)
	}
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if _, err := Tools(d, open(t, d)); err == nil {
		t.Error("Tools with no cache gave no error")
	}
	d.Machine.(*fake.Machine).Err = nil
	d.Files.(*fake.Files).Fail["read /r/go.mod"] = errors.New("broken")
	if _, err := Tools(d, open(t, d)); err == nil {
		t.Error("Tools with go.mod unreadable gave no error")
	}
}

func TestPathGivesTheProgramOnceItIsFetchedAndChecked(t *testing.T) {
	d := pinned(t)
	got, err := Path(ctx, d, open(t, d), "shellcheck")
	if err != nil || got != program(t, d) {
		t.Errorf("Path = %q, %v; want %q", got, err, program(t, d))
	}
	if _, err := Path(ctx, d, open(t, d), "lychee"); err == nil || !strings.Contains(err.Error(), "holds no program lychee") {
		t.Errorf("Path of a tool not pinned gave %v", err)
	}
}

func TestAProgramIsHashedAgainOnlyOnceItsFileHasChanged(t *testing.T) {
	d := pinned(t)
	files := d.Files.(*fake.Files)
	hydrate(t, d)
	// Once a run holds the program to the lock, kit keeps its stamp, and the next run reads none of it.
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err != nil {
		t.Fatal(err)
	}
	files.Fail["read "+program(t, d)] = errors.New("read again")
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err != nil {
		t.Errorf("Path with the program's stamp kept gave %v; want no read of the program", err)
	}
	delete(files.Fail, "read "+program(t, d))
	// A change to the file changes its stamp, so kit hashes the program again, and refuses it.
	files.Chmod(program(t, d), 0o755)
	files.Write(program(t, d), []byte("changed in the cache"), 0o755)
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil || !strings.Contains(err.Error(), "is not the program kit.lock names") {
		t.Errorf("Path of a program changed since its stamp was kept gave %v; want it refused", err)
	}
	// A failed stamp of the program, or no place to keep stamps, is the run's.
	d.Machine.(*fake.Machine).StateErr = errors.New("no home")
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil || !strings.Contains(err.Error(), "no home") {
		t.Errorf("Path with no state gave %v", err)
	}
	d.Machine.(*fake.Machine).StateErr = nil
	files.Fail["stamp "+program(t, d)] = errors.New("broken")
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("Path with the program's stamp broken gave %v", err)
	}
}

func TestANewStampIsNotKeptNorOneKitCannotWrite(t *testing.T) {
	for _, fail := range []string{"", "write /state/kit/checked/*"} {
		d := pinned(t)
		files := d.Files.(*fake.Files)
		if fail == "" {
			// A file changed within the last two seconds may change again within its clock's tick, and keep its stamp.
			files.Now = d.Clock.Now().Add(-time.Second)
		} else {
			files.Fail[fail] = errors.New("read-only")
		}
		hydrate(t, d)
		if _, err := Path(ctx, d, open(t, d), "shellcheck"); err != nil {
			t.Fatalf("with %q, Path gave %v; want the program, its stamp not kept", fail, err)
		}
		files.Fail["read "+program(t, d)] = errors.New("read again")
		if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil {
			t.Errorf("with %q, the next Path did not read the program again", fail)
		}
	}
}

func TestNothingRunsOrFetchesAProgramTwoPinsName(t *testing.T) {
	d := pinned(t)
	lock := open(t, d).Lock
	lock.Pins["kit:other"] = lock.Pins["kit:shellcheck"]
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	want := "the program shellcheck is both kit:other's and kit:shellcheck's"
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Fetch gave %v; want %q", err, want)
	}
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Path gave %v; want %q", err, want)
	}
}

func TestNothingFetchesOrRunsFromALockOfTheFirstShape(t *testing.T) {
	// A kit.yml written anew by hand leaves kit.lock of its first shape: kit must neither take a link out nor run
	// whatever the PATH holds.
	d := pinned(t)
	hydrate(t, d)
	d.Files.Write("/r/kit.lock", []byte(`{"tools": {"shellcheck": {"version": "0.11.0"}}}`), 0o644)
	want := "kit.lock at /r is of its first shape, keyed by tools' names: kit tools lock makes it again"
	if _, err := Fetch(ctx, d, open(t, d)); err == nil || err.Error() != want {
		t.Errorf("Fetch gave %v; want %q", err, want)
	}
	if err := Exec(ctx, d, open(t, d), []string{"shellcheck"}, nil); err == nil || err.Error() != want {
		t.Errorf("Exec gave %v; want %q", err, want)
	}
}

func TestPathSaysAProgramTheLockHoldsForAnotherPlatformOnly(t *testing.T) {
	d := pinned(t)
	lock := open(t, d).Lock
	delete(lock.Pins["kit:shellcheck"].Files["linux/amd64"].Programs, "shellcheck")
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	want := "kit.lock holds no program shellcheck of kit:shellcheck for linux/amd64"
	if _, err := Path(ctx, d, open(t, d), "shellcheck"); err == nil || err.Error() != want {
		t.Errorf("Path gave %v; want %q", err, want)
	}
}

func TestWhereGivesTheTreesFolder(t *testing.T) {
	d := pinned(t)
	for _, tool := range []string{"kit:shellcheck", "shellcheck"} {
		if got, err := Where(ctx, d, open(t, d), tool); err != nil || got != treeDir(t, d) {
			t.Errorf("Where(%s) = %q, %v; want %q", tool, got, err, treeDir(t, d))
		}
	}
	if _, err := d.Files.Read(program(t, d)); err != nil {
		t.Errorf("Where did not fetch the tree: %v", err)
	}
	if _, err := Where(ctx, d, open(t, d), "lychee"); err == nil || err.Error() != "no pin puts lychee on the PATH: kit tools lists the pins" {
		t.Errorf("Where of a tool not pinned gave %v", err)
	}
	d.Machine.(*fake.Machine).Arch = "riscv64"
	if _, err := Where(ctx, d, open(t, d), "kit:shellcheck"); err == nil || err.Error() != "kit.lock holds no file of kit:shellcheck for linux/riscv64" {
		t.Errorf("Where on a platform the lock does not cover gave %v", err)
	}
	d.Machine.(*fake.Machine).Arch = "amd64"
	d.Machine.(*fake.Machine).Err = errors.New("no home")
	if _, err := Where(ctx, d, open(t, d), "kit:shellcheck"); err == nil || err.Error() != "no home" {
		t.Errorf("Where with no cache gave %v", err)
	}
	d.Machine.(*fake.Machine).Err = nil
	e := pinned(t)
	e.Downloads = failingDownloads{}
	if _, err := Where(ctx, e, open(t, e), "kit:shellcheck"); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("Where with nothing fetched and the forge away gave %v", err)
	}
	d.Files.Write("/r/kit.lock", []byte(`{"tools": {"shellcheck": {"version": "0.11.0"}}}`), 0o644)
	if _, err := Where(ctx, d, open(t, d), "kit:shellcheck"); err == nil || !strings.Contains(err.Error(), "of its first shape") {
		t.Errorf("Where from a lock of the first shape gave %v", err)
	}
	d.Once = false
	if _, err := Where(ctx, d, open(t, d), "kit:shellcheck"); err == nil || !strings.Contains(err.Error(), "trust") {
		t.Errorf("Where in a checkout not trusted gave %v", err)
	}
}
