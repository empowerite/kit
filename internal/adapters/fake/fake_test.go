package fake

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// The fake files stand for the machine's, so each test here says what the real files do, as the os adapter's tests
// say it of the real ones.
var _ ports.Files = NewFiles()

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestWriteMakesTheDirectoriesAboveAndReadGivesTheBytes(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/a/b/c", []byte("x"), 0o644))
	got, err := f.Read("/a/b/c")
	if err != nil || string(got) != "x" {
		t.Errorf("Read = %q, %v; want x", got, err)
	}
	if want := []string{"/a", "/a/b", "/a/b/c"}; !reflect.DeepEqual(f.Paths(), want) {
		t.Errorf("Paths = %q; want %q", f.Paths(), want)
	}
	if info, _ := f.Stat("/a/b"); !info.IsDir() || info.Name() != "b" || info.ModTime() != (time.Time{}) || info.Sys() != nil {
		t.Errorf("Stat(/a/b) = %+v; want a directory named b", info)
	}
}

func TestWriteReplacesAWritableFileAndRefusesAReadOnlyOne(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/a", []byte("x"), 0o644))
	must(t, f.Write("/a", []byte("y"), 0o600))
	if got, _ := f.Read("/a"); string(got) != "y" {
		t.Errorf("Read = %q; want y", got)
	}
	must(t, f.Chmod("/a", 0o444))
	if err := f.Write("/a", []byte("z"), 0o644); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Write over a read-only file gave %v; want fs.ErrPermission", err)
	}
	if err := f.Write("/", []byte("z"), 0o644); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Write over a directory gave %v; want fs.ErrPermission", err)
	}
	if info, _ := f.Stat("/a"); info.Mode() != 0o444 || info.Size() != 1 {
		t.Errorf("Stat(/a) = %v, %d; want -r--r--r-- and one byte", info.Mode(), info.Size())
	}
}

func TestAFileStandsInTheWayOfADirectory(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/a", []byte("x"), 0o644))
	for _, err := range []error{f.Write("/a/b", nil, 0o644), f.MakeDir("/a/b"), f.Link("t", "/a/b"), f.Rename("/a", "/a/b/c")} {
		if !errors.Is(err, fs.ErrExist) {
			t.Errorf("an act under the file /a gave %v; want fs.ErrExist", err)
		}
	}
}

func TestReadFollowsLinksAndRefusesWhatIsNotAFile(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/d/file", []byte("x"), 0o644))
	must(t, f.Link("file", "/d/relative"))
	must(t, f.Link("/d/relative", "/abs"))
	if got, err := f.Read("/abs"); err != nil || string(got) != "x" {
		t.Errorf("Read through two links = %q, %v; want x", got, err)
	}
	if got, err := f.ReadLink("/abs"); err != nil || got != "/d/relative" {
		t.Errorf("ReadLink = %q, %v; want /d/relative", got, err)
	}
	if _, err := f.ReadLink("/d/file"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("ReadLink of a file gave %v; want fs.ErrInvalid", err)
	}
	if info, _ := f.Stat("/abs"); info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("Stat of a link = %v; want a link", info.Mode())
	}
	if err := f.Link("x", "/abs"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Link over a link gave %v; want fs.ErrExist", err)
	}
	for _, name := range []string{"/d", "/none"} {
		if _, err := f.Read(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Read(%s) gave %v; want fs.ErrNotExist", name, err)
		}
	}
}

func TestRemoveTakesAFileOrAnEmptyDirectory(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/d/file", []byte("x"), 0o644))
	if err := f.Remove("/d"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Remove of a directory that holds a file gave %v; want fs.ErrExist", err)
	}
	must(t, f.Remove("/d/file"))
	must(t, f.Remove("/d"))
	if err := f.Remove("/d"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Remove of nothing gave %v; want fs.ErrNotExist", err)
	}
	if _, err := f.Stat("/d"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of nothing gave %v; want fs.ErrNotExist", err)
	}
}

func TestRenameMovesADirectoryAndAllItHolds(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/part/x/file", []byte("x"), 0o644))
	must(t, f.Rename("/part", "/whole"))
	if want := []string{"/whole", "/whole/x", "/whole/x/file"}; !reflect.DeepEqual(f.Paths(), want) {
		t.Errorf("Paths = %q; want %q", f.Paths(), want)
	}
	if err := f.Rename("/part", "/other"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Rename of nothing gave %v; want fs.ErrNotExist", err)
	}
	if err := f.Chmod("/none", 0o644); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Chmod of nothing gave %v; want fs.ErrNotExist", err)
	}
}

func TestFailTakesAPathsStart(t *testing.T) {
	f := NewFiles()
	f.Fail["write /a/b.part-*"] = errors.New("broken")
	if err := f.Write("/a/b.part-xyz/c", nil, 0o644); err == nil || err.Error() != "broken" {
		t.Errorf("Write below a failing start gave %v; want broken", err)
	}
	must(t, f.Write("/a/b/c", nil, 0o644))
	if got, err := f.Read("/a/b/c"); got == nil || len(got) != 0 || err != nil {
		t.Errorf("Read of an empty file = %v, %v; want no bytes, and not nil, as the machine's files give", got, err)
	}
}

func TestListGivesWhatADirectoryHoldsAndStatWhenItWasMade(t *testing.T) {
	f := NewFiles()
	at := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	f.Now = at
	must(t, f.Write("/d/b/x", nil, 0o644))
	must(t, f.Link("t", "/d/a"))
	must(t, f.Write("/d/c", nil, 0o644))
	if got, err := f.List("/d"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) || err != nil {
		t.Errorf("List(/d) = %q, %v; want a, b, and c", got, err)
	}
	if got, err := f.List("/d/b/"); !reflect.DeepEqual(got, []string{"x"}) || err != nil {
		t.Errorf("List(/d/b/) = %q, %v; want x", got, err)
	}
	if _, err := f.List("/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("List of nothing gave %v; want fs.ErrNotExist", err)
	}
	if _, err := f.List("/d/c"); err == nil {
		t.Error("List of a file gave no error")
	}
	for _, p := range []string{"/d", "/d/a", "/d/c"} {
		if info, _ := f.Stat(p); !info.ModTime().Equal(at) {
			t.Errorf("Stat(%s).ModTime() = %v; want %v", p, info.ModTime(), at)
		}
	}
}

func TestRenameRefusesWhereADirectoryHoldsSomethingAlready(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/a/x", nil, 0o644))
	must(t, f.Write("/b/y", nil, 0o644))
	if err := f.Rename("/a", "/b"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Rename onto a directory that holds something gave %v; want fs.ErrExist", err)
	}
	if got, _ := f.List("/b"); !reflect.DeepEqual(got, []string{"y"}) {
		t.Errorf("after a refused Rename, /b holds %q; want y alone", got)
	}
}

func TestFailMakesAnActFail(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/a", []byte("x"), 0o644))
	broken := errors.New("broken")
	for _, act := range []string{"read /a", "write /a", "link /b", "remove /a", "stat /a", "mkdir /d", "rename /a", "chmod /a",
		"list /"} {
		f.Fail[act] = broken
	}
	_, read := f.Read("/a")
	_, stat := f.Stat("/a")
	_, list := f.List("/")
	for _, err := range []error{read, f.Write("/a", nil, 0), f.Link("t", "/b"), f.Remove("/a"), stat, list, f.MakeDir("/d"),
		f.Rename("/a", "/c"), f.Chmod("/a", 0)} {
		if !errors.Is(err, broken) {
			t.Errorf("a failing act gave %v; want broken", err)
		}
	}
}

func TestTheOthersSayWhatTheyAreSetTo(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	if got := (&Clock{at}).Now(); !got.Equal(at) {
		t.Errorf("Clock.Now = %v; want %v", got, at)
	}
	g := &Git{RootDir: "/r", CommonDir: "/r/.git", Tracks: map[string]bool{"a": true}}
	if root, _, common, err := g.Root(ctx, "/r/x"); root != "/r" || common != "/r/.git" || err != nil {
		t.Errorf("Git.Root = %s, %s, %v", root, common, err)
	}
	if yes, _ := g.Tracked(ctx, "/r", "a"); !yes {
		t.Error("Git.Tracked(a) = false; want true")
	}
	g.Roots = map[string]string{"/r/worktrees/7": "/r/.git"}
	for root, want := range map[string]string{"/r": "/r/.git", "/r/worktrees/7": "/r/.git", "/elsewhere": ""} {
		if common, err := g.Common(root); common != want || (err != nil) != (want == "") {
			t.Errorf("Git.Common(%s) = %q, %v; want %q", root, common, err, want)
		}
	}
	if _, err := (&Git{Err: errors.New("broken")}).Common("/r"); err == nil {
		t.Error("Git.Common of a broken git gave no error")
	}
	p := &Presence{Proof: ports.Proof{Kind: "touch-id"}}
	if got, _ := p.Prove(ctx, "approve", "abc"); got.Kind != "touch-id" || !reflect.DeepEqual(p.Asked, []string{"approve"}) {
		t.Errorf("Presence.Prove = %+v, asked %q", got, p.Asked)
	}
	r := &Processes{Answer: func(c ports.Cmd) (int, error) { return len(c.Args), nil }}
	if code, _ := r.Run(ctx, ports.Cmd{Path: "x", Args: []string{"a", "b"}}); code != 2 || len(r.Runs) != 1 {
		t.Errorf("Processes.Run = %d, with %d runs kept; want 2 and 1", code, len(r.Runs))
	}
}

func TestReleasesAndDownloadsGiveWhatTheyHold(t *testing.T) {
	ctx := context.Background()
	r := &Releases{Pre: map[string]bool{"o/r v2": true}}
	r.Put("o/r", "v1", "a", "https://x/a", "")
	r.Put("o/r", "v2", "b", "https://x/b", "")
	r.Put("o/r", "v2", "c", "https://x/c", "")
	if a, err := r.Assets(ctx, "o/r", "v1"); len(a) != 1 || a["a"].URL != "https://x/a" || err != nil {
		t.Errorf("Assets = %+v, %v; want v1's one file", a, err)
	}
	if _, err := r.Assets(ctx, "o/r", "v9"); err == nil {
		t.Error("Assets of a release that is not there gave no error")
	}
	if list, err := r.List(ctx, "o/r"); !reflect.DeepEqual(list, []ports.Release{{Tag: "v2", Prerelease: true}, {Tag: "v1"}}) || err != nil {
		t.Errorf("List = %+v, %v", list, err)
	}
	if _, err := r.List(ctx, "o/none"); err == nil {
		t.Error("List of a repository with no release gave no error")
	}
	d := Downloads{"https://x/a": []byte("a")}
	if got, err := d.Get(ctx, "https://x/a", 1); string(got) != "a" || err != nil {
		t.Errorf("Get = %q, %v", got, err)
	}
	if _, err := d.Get(ctx, "https://x/a", 0); err == nil {
		t.Error("Get of more than the limit gave no error")
	}
	if _, err := d.Get(ctx, "https://x/b", 1); err == nil {
		t.Error("Get of nothing gave no error")
	}
}

func TestTheMachineAndTheReplacingSayWhatTheyAreSetTo(t *testing.T) {
	m := &Machine{OS: "linux", Arch: "arm64", CacheDir: "/c", StateDir: "/s", Kit: "/k", Env: []string{"A=1"}, Argv: []string{"kit"}}
	var _ ports.Machine = m
	cache, _ := m.Cache()
	state, _ := m.State()
	kit, _ := m.Executable()
	if m.Platform() != "linux/arm64" || cache != "/c" || state != "/s" || kit != "/k" || m.Environ()[0] != "A=1" || m.Args()[0] != "kit" {
		t.Errorf("the machine said %s %s %s %s %v %v", m.Platform(), cache, state, kit, m.Environ(), m.Args())
	}
	p := &Processes{ReplaceErr: errors.New("x")}
	if err := p.Replace(ports.Cmd{Path: "a"}); err == nil || len(p.Replaced) != 1 {
		t.Errorf("Replace = %v, with %d kept", err, len(p.Replaced))
	}
}

func TestProcessesPrintWhatTheyAreSetToWithNoAnswer(t *testing.T) {
	var out strings.Builder
	p := &Processes{Prints: map[string]string{"status --json": "{}"}}
	if code, err := p.Run(context.Background(), ports.Cmd{Path: "direnv", Args: []string{"status", "--json"}, Stdout: &out}); code != 0 || err != nil || out.String() != "{}" {
		t.Errorf("Run = %d, %v, %q", code, err, out.String())
	}
	if code, _ := p.Run(context.Background(), ports.Cmd{Path: "direnv", Args: []string{"allow"}}); code != 0 {
		t.Errorf("Run with nowhere to print = %d", code)
	}
}

func TestEachChangeToAFileChangesItsStamp(t *testing.T) {
	f := NewFiles()
	f.Now = time.Unix(100, 0)
	f.Write("/a", []byte("x"), 0o644)
	f.Link("a", "/to-a")
	first, err := f.Stamp("/to-a")
	if err != nil || first.Changed != f.Now {
		t.Fatalf("Stamp through a link = %v, %v; want the file's, changed at %v", first, err, f.Now)
	}
	stamps := map[string]bool{first.Of: true}
	for _, change := range []func(){
		func() { f.Write("/a", []byte("x"), 0o644) },
		func() { f.Chmod("/a", 0o600) },
		func() { f.Rename("/a", "/b"); f.Rename("/b", "/a") },
	} {
		change()
		s, _ := f.Stamp("/a")
		if stamps[s.Of] {
			t.Errorf("a change kept the stamp %q", s.Of)
		}
		stamps[s.Of] = true
	}
	if _, err := f.Stamp("/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stamp of nothing gave %v; want fs.ErrNotExist", err)
	}
	f.Fail["stamp /a"] = errors.New("broken")
	if _, err := f.Stamp("/a"); err == nil {
		t.Error("Stamp with Fail gave no error")
	}
}

// clone gives a fake git with a checkout of main at /r, and a tree at /r/w with the branch w out.
func clone() *Git {
	return &Git{RootDir: "/r",
		Trees: []ports.Worktree{{Path: "/r", Head: "a", Branch: "main", Main: true}, {Path: "/r/w", Head: "b", Branch: "w"}},
		Heads: map[string]string{"main": "a", "w": "b"}, Dirt: map[string]bool{},
		Remotes: map[string]string{"origin": "git@github.com:o/r.git"}, Tracking: map[string]string{"origin/main": "c"},
		Defaults: map[string]string{"origin": "main"}, Fails: map[string]error{}}
}

func TestTheFakeGitReadsWhatItIsGiven(t *testing.T) {
	var _ ports.Git = &Git{}
	g := clone()
	g.Dirt["/r/w"] = true
	if trees, err := g.Worktrees(ctx, "/r"); len(trees) != 2 || err != nil {
		t.Errorf("Worktrees = %+v, %v", trees, err)
	}
	if b, err := g.Branches(ctx, "/r"); !reflect.DeepEqual(b, []ports.Branch{{Name: "main", Tip: "a"}, {Name: "w", Tip: "b"}}) || err != nil {
		t.Errorf("Branches = %+v, %v; want them sorted", b, err)
	}
	if dirty, _ := g.Dirty(ctx, "/r/w"); !dirty {
		t.Error("Dirty of a tree Dirt names gave false")
	}
	g.Ignores = map[string][]string{"/r/w": {".env"}}
	if files, err := g.Ignored(ctx, "/r/w"); len(files) != 1 || err != nil {
		t.Errorf("Ignored = %q, %v", files, err)
	}
	if url, err := g.Remote(ctx, "/r", "origin"); url != "git@github.com:o/r.git" || err != nil {
		t.Errorf("Remote = %q, %v", url, err)
	}
	if branch, err := g.Default(ctx, "/r", "origin"); branch != "main" || err != nil {
		t.Errorf("Default = %q, %v", branch, err)
	}
	if _, err := g.Remote(ctx, "/r", "up"); err == nil {
		t.Error("Remote of a remote there is none of gave no error")
	}
	if _, err := g.Default(ctx, "/r", "up"); err == nil {
		t.Error("Default of a remote there is none of gave no error")
	}
}

func TestTheFakeGitsActsRefuseAsGitDoes(t *testing.T) {
	g := clone()
	g.Trees = append(g.Trees, ports.Worktree{Path: "/r/l", Branch: "l", Locked: true}, ports.Worktree{Path: "/gone", Branch: "g", Gone: true})
	g.Heads["g"] = "g"
	g.Dirt["/r/w"] = true
	for path, said := range map[string]string{"/none": "is not a working tree", "/r": "is a main working tree",
		"/r/l": "locked", "/r/w": "modified or untracked"} {
		if err := g.RemoveWorktree(ctx, "/r", path); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("RemoveWorktree(%s) gave %v; want %q", path, err, said)
		}
	}
	for branch, said := range map[string]string{"none": "there is no branch", "w": "used by a worktree"} {
		if err := g.DeleteBranch(ctx, "/r", branch, g.Heads[branch]); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("DeleteBranch(%s) gave %v; want %q", branch, err, said)
		}
	}
	if err := g.DeleteBranch(ctx, "/r", "w", "x"); err == nil || !strings.Contains(err.Error(), "points to b now") {
		t.Errorf("DeleteBranch of a branch that moved gave %v", err)
	}
	g.Dirt["/r/w"] = false
	fetched := false
	g.Fetched = func(*Git) { fetched = true }
	for _, err := range []error{g.Fetch(ctx, "/r", "origin"), g.RemoveWorktree(ctx, "/r", "/r/w"), g.PruneWorktrees(ctx, "/r"),
		g.DeleteBranch(ctx, "/r", "w", "b"), g.DeleteBranch(ctx, "/r", "g", "g"), g.FastForward(ctx, "/r", "main", "origin/main")} {
		must(t, err)
	}
	want := []string{"fetch origin", "remove /r/w", "prune", "delete w", "delete g", "forward /r main origin/main"}
	if !fetched || !reflect.DeepEqual(g.Did, want) || g.Heads["main"] != "c" || g.Trees[0].Head != "c" || len(g.Trees) != 2 {
		t.Errorf("the acts did %q, leaving %+v and %+v", g.Did, g.Trees, g.Heads)
	}
	g.Fetched = nil
	must(t, g.Fetch(ctx, "/r", "origin"))
	// An act that Fails names fails, and is not kept as done.
	for _, act := range []string{"fetch origin", "remove /r/l", "prune", "delete x", "forward /r main origin/main"} {
		g.Fails[act] = errors.New("broken")
	}
	g.Trees[1].Locked = false
	g.Heads["x"] = "x"
	for _, err := range []error{g.Fetch(ctx, "/r", "origin"), g.RemoveWorktree(ctx, "/r", "/r/l"), g.PruneWorktrees(ctx, "/r"),
		g.DeleteBranch(ctx, "/r", "x", "x"), g.FastForward(ctx, "/r", "main", "origin/main")} {
		if err == nil {
			t.Error("an act Fails names gave no error")
		}
	}
	if len(g.Did) != len(want)+1 {
		t.Errorf("failed acts were kept as done: %q", g.Did)
	}
}

func TestTheFakeChangesGiveWhatTheyHold(t *testing.T) {
	var _ ports.Changes = &Changes{}
	c := &Changes{Held: map[string][]ports.Change{"o/r w": {{Number: 1, State: "merged"}}}}
	if got, err := c.Of(ctx, "o/r", "w"); len(got) != 1 || err != nil || !reflect.DeepEqual(c.Asked, []string{"o/r w"}) {
		t.Errorf("Of = %+v, %v, asked %q", got, err, c.Asked)
	}
	// A head holds itself, and each commit Comes names for it.
	c.Comes = map[string][]string{"h": {"a"}}
	for commit, want := range map[string]bool{"h": true, "a": true, "b": false} {
		if held, err := c.Holds(ctx, "o/r", "h", commit); held != want || err != nil {
			t.Errorf("Holds of %s = %v, %v; want %v", commit, held, err, want)
		}
	}
	c.Holding = errors.New("broken")
	if _, err := c.Holds(ctx, "o/r", "h", "a"); err == nil {
		t.Error("Holds where the forge fails gave no error")
	}
}

func TestAFakeCloneIsMadeWorkByWork(t *testing.T) {
	g := NewClone("/r", "https://github.com/o/r.git").Work("w", "b", "/r/w").Work("x", "c", "")
	if len(g.Trees) != 2 || g.Trees[1] != (ports.Worktree{Path: "/r/w", Head: "b", Branch: "w"}) || g.Heads["x"] != "c" ||
		g.Tracking["origin/main"] != "m" || g.Defaults["origin"] != "main" {
		t.Errorf("NewClone and Work gave %+v", g)
	}
	// A read that Fails names is done as many times as Before says, and fails after.
	g.Fails["branches"], g.Before["branches"] = errors.New("broken"), 1
	if _, err := g.Branches(ctx, "/r"); err != nil {
		t.Errorf("the first read gave %v", err)
	}
	if _, err := g.Branches(ctx, "/r"); err == nil {
		t.Error("the second read gave no error")
	}
	c := (&Changes{}).Put("o/r", "w", 1, "merged", "b").Put("o/r", "w", 2, "open", "b2")
	if got, _ := c.Of(ctx, "o/r", "w"); len(got) != 2 || got[1].State != "open" {
		t.Errorf("Put gave %+v", got)
	}
}

func TestTheUmaskTakesBitsFromWhatIsMade(t *testing.T) {
	f := NewFiles()
	f.Umask = 0o077
	must(t, f.Write("/d/file", nil, 0o755))
	must(t, f.Write("/d/file", nil, 0o644))
	for at, want := range map[string]fs.FileMode{"/d": fs.ModeDir | 0o700, "/d/file": 0o700} {
		if info, _ := f.Stat(at); info.Mode() != want {
			t.Errorf("%s is %v; want %v, the umask's bits taken out", at, info.Mode(), want)
		}
	}
	must(t, f.Chmod("/d/file", 0o555))
	if info, _ := f.Stat("/d/file"); info.Mode() != 0o555 {
		t.Errorf("Chmod gave %v; want 0555, which no umask touches", info.Mode())
	}
}

func TestAReadOnlyDirectoryTakesNothingNewAndGivesNothingUp(t *testing.T) {
	f := NewFiles()
	must(t, f.Write("/ro/file", nil, 0o644))
	must(t, f.Write("/rw/file", nil, 0o644))
	must(t, f.Chmod("/ro", 0o555))
	for what, err := range map[string]error{
		"Write of a new file": f.Write("/ro/new", nil, 0o644),
		"Write below it":      f.Write("/ro/sub/new", nil, 0o644),
		"MakeDir below it":    f.MakeDir("/ro/sub/deeper"),
		"Link":                f.Link("file", "/ro/link"),
		"Remove":              f.Remove("/ro/file"),
		"Rename out of it":    f.Rename("/ro/file", "/moved"),
		"Rename into it":      f.Rename("/rw/file", "/ro/other"),
	} {
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s in a read-only directory gave %v; want fs.ErrPermission", what, err)
		}
	}
	if want := []string{"/ro", "/ro/file", "/rw", "/rw/file"}; !reflect.DeepEqual(f.Paths(), want) {
		t.Errorf("Paths = %q; want %q, as before", f.Paths(), want)
	}
	must(t, f.Write("/ro/file", []byte("x"), 0o644))
	must(t, f.MakeDir("/ro"))
	must(t, f.Chmod("/ro", 0o755))
	must(t, f.Rename("/ro/file", "/ro/moved"))
	must(t, f.Remove("/ro/moved"))
}
