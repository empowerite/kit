package toolchain

import (
	"errors"
	"io/fs"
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

// program gives where the cache keeps shellcheck's program for linux/amd64.
func program(t *testing.T, d Desk) string {
	t.Helper()
	f := open(t, d).Lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	return "/cache/kit/tools/" + strings.TrimPrefix(f.Programs["shellcheck"].Digest, "sha256:") + "/shellcheck"
}

func TestFetchNamesAFolderForItsDigestOnlyWhenWhole(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	got, err := d.Files.Read(program(t, d))
	if err != nil || string(got) != "shellcheck 0.11.0 for linux/amd64" {
		t.Errorf("the cache holds %q, %v; want shellcheck's program", got, err)
	}
	if info, _ := d.Files.Stat(program(t, d)); info.Mode().Perm() != 0o555 {
		t.Errorf("the program is %v; want read-only, and runnable", info.Mode())
	}
	for _, p := range d.Files.(*fake.Files).Paths() {
		if strings.HasSuffix(p, ".part") {
			t.Errorf("a fetch left %s behind", p)
		}
	}
}

func TestFetchMakesAgainAPartLeftByAStoppedFetch(t *testing.T) {
	d := pinned(t)
	dir := strings.TrimSuffix(program(t, d), "/shellcheck")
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
	dir := strings.TrimSuffix(program(t, d), "/shellcheck")
	files := d.Files.(*fake.Files)
	files.Now = now.Add(-2 * time.Hour)
	files.Write("/cache/kit/tools/0000.part-old/x", []byte("half"), 0o555)
	files.Now = now.Add(-time.Minute)
	files.Write(dir+".part-live/shellcheck", []byte("half"), 0o555)
	files.Write("/cache/kit/tools/other/x", []byte("whole"), 0o555)
	hydrate(t, d)
	for path, want := range map[string]bool{"/cache/kit/tools/0000.part-old": false, dir + ".part-live/shellcheck": true,
		"/cache/kit/tools/other/x": true, program(t, d): true} {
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
		r.Files.Write(to+"/shellcheck", []byte("from the other fetch"), 0o555)
	}
	return r.Files.Rename(from, to)
}

func TestTwoFetchesAtOnceKeepTheFolderTheFirstNamed(t *testing.T) {
	d := pinned(t)
	dir := strings.TrimSuffix(program(t, d), "/shellcheck")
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
	dir := strings.TrimSuffix(program(t, d), "/shellcheck")
	d.Files.(*fake.Files).Chmod(program(t, d), 0o644)
	d.Files.Remove(program(t, d))
	d.Files.Remove(dir)
	if got, _ := d.Files.Read("/r/.kit/bin/shellcheck"); string(got) != "kit itself" {
		t.Errorf("with the cache cleared, the link leads to %q; want kit", got)
	}
	if err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil); err != nil {
		t.Errorf("with the cache cleared, RunTool gave %v; want it to fetch again", err)
	}
}

func TestTwoProgramsFromOneArchiveAreEachKeptWhole(t *testing.T) {
	d := pinned(t)
	lock := open(t, d).Lock
	f := lock.Pins["kit:shellcheck"].Files["linux/amd64"]
	f.Programs["readme"] = LockedProgram{"shellcheck-v0.11.0/README.txt", digestOf([]byte("read me"))}
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	hydrate(t, d)
	for _, name := range []string{"shellcheck", "readme"} {
		if _, err := Path(ctx, d, open(t, d), name); err != nil {
			t.Errorf("Path(%s) gave %v", name, err)
		}
	}
	if got, _ := d.Files.ReadLink("/r/.kit/bin/readme"); got != "../kit" {
		t.Errorf(".kit/bin/readme leads to %q; want ../kit", got)
	}
	// Fetched again, each program is whole already, and the forge is not asked.
	d.Downloads = failingDownloads{}
	hydrate(t, d)
	// One program of the two gone from the cache is fetched again alone.
	readme, _ := Path(ctx, d, open(t, d), "readme")
	d.Files.(*fake.Files).Chmod(readme, 0o644)
	d.Files.Remove(readme)
	d.Files.Remove(strings.TrimSuffix(readme, "/readme"))
	d.Downloads = d.Releases.(*forge)
	hydrate(t, d)
	if got, _ := d.Files.Read(readme); string(got) != "read me" {
		t.Errorf("the program fetched again holds %q", got)
	}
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
	d.Downloads.(*forge).files[f.URL] = tgz(t, map[string]string{"shellcheck-v0.11.0/shellcheck": "another program"})
	lock := open(t, d).Lock
	l := lock.Pins["kit:shellcheck"]
	f.Digest = digestOf(d.Downloads.(*forge).files[f.URL])
	l.Files["linux/amd64"] = f
	d.Files.Write("/r/kit.lock", lock.JSON(), 0o644)
	p, _ = Fetch(ctx, d, open(t, d))
	if r := plan.Hydrate(ctx, p); r.Err == nil || !strings.Contains(r.Err.Error(), "is not the program kit.lock names") {
		t.Errorf("hydrating the fetch gave %v; want one that says the program is not the lock's", r.Err)
	}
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
	for _, act := range []string{"write", "rename", "remove", "list", "stat"} {
		e := pinned(t)
		dir := strings.TrimSuffix(program(t, e), "/shellcheck")
		e.Files.Write(dir+".part/shellcheck", []byte("half"), 0o644)
		target := map[string]string{"write": dir + ".part-*", "rename": dir + ".part-*", "remove": dir + ".part/shellcheck",
			"list": "/cache/kit/tools", "stat": dir + ".part"}[act]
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
	e.Files.(*fake.Files).Fail["stat "+strings.TrimSuffix(program(t, e), "/shellcheck")] = errors.New("broken")
	p, _ := Fetch(ctx, e, open(t, e))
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

func TestRunToolRefusesAProgramWhoseDigestDiffers(t *testing.T) {
	d := pinned(t)
	hydrate(t, d)
	d.Files.(*fake.Files).Chmod(program(t, d), 0o755)
	d.Files.Write(program(t, d), []byte("changed in the cache"), 0o755)
	err := RunTool(ctx, d, "/r/.kit/bin/shellcheck", nil)
	if err == nil || !strings.Contains(err.Error(), "is not the program kit.lock names") {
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
	if got, _ := Tools(d, open(t, d)); got[1].State != "fetched here, and checked" {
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
