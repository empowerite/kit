package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/ports"
	"github.com/empowerite/kit/internal/sources"
)

var ctx = context.Background()

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// tgz gives a .tar.gz that holds each file given, by its path.
func tgz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		text := files[name]
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(text))}); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(text))
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

// zipped gives a .zip that holds each file given, by its path.
func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		text := files[name]
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(text))
	}
	w.Close()
	return b.Bytes()
}

// forge is a forge's releases and downloads, in memory: each file by its address, and what GitHub keeps of it.
type forge struct {
	files   map[string][]byte // by address
	digests map[string]string // what GitHub keeps, by address; "" for none
	pre     map[string]bool   // a pre-release, by "repo tag"
	fail    error
	asked   int // how many times a release was read
}

func newForge() *forge {
	return &forge{files: map[string][]byte{}, digests: map[string]string{}, pre: map[string]bool{}}
}

func address(repo, tag, name string) string {
	return "https://github.com/" + repo + "/releases/download/" + tag + "/" + name
}

// release puts a file in a release, with GitHub's digest of it where keep is true.
func (f *forge) release(repo, tag, name string, body []byte, keep bool) {
	url := address(repo, tag, name)
	f.files[url] = body
	if keep {
		f.digests[url] = sha(body)
	}
}

func (f *forge) Assets(_ context.Context, repo, tag string) (map[string]ports.Asset, error) {
	f.asked++
	assets := map[string]ports.Asset{}
	for url := range f.files {
		if name, ok := strings.CutPrefix(url, address(repo, tag, "")); ok {
			assets[name] = ports.Asset{URL: url, Digest: f.digests[url]}
		}
	}
	if len(assets) == 0 || f.fail != nil {
		return nil, errors.Join(f.fail, fmt.Errorf("github: %s has no release %s", repo, tag))
	}
	return assets, nil
}

// List gives each release of a repository the forge holds a file of, by its tag, in no order: kit sorts them.
func (f *forge) List(_ context.Context, repo string) ([]ports.Release, error) {
	tags := map[string]bool{}
	for url := range f.files {
		if rest, ok := strings.CutPrefix(url, "https://github.com/"+repo+"/releases/download/"); ok {
			tag, _, _ := strings.Cut(rest, "/")
			tags[tag] = true
		}
	}
	var list []ports.Release
	for _, tag := range slices.Sorted(maps.Keys(tags)) {
		list = append(list, ports.Release{Tag: tag, Prerelease: f.pre[repo+" "+tag]})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("github: %s has no release", repo)
	}
	return list, nil
}

func (f *forge) Get(_ context.Context, url string, limit int64) ([]byte, error) {
	if body, ok := f.files[url]; ok {
		if int64(len(body)) > limit {
			return nil, fmt.Errorf("download: %s holds more than %d bytes", url, limit)
		}
		return body, nil
	}
	return nil, fmt.Errorf("download: %s: not found", url)
}

// shellcheck is kit's own entry of shellcheck, with each platform's archive of that version in the forge.
func shellcheck(t *testing.T, f *forge, version string, keep bool) sources.Template {
	t.Helper()
	list, _ := sources.List()
	e := list["shellcheck"]
	for _, p := range sources.Platforms {
		name := strings.ReplaceAll(e.Files[p], "{version}", version)
		body := tgz(t, map[string]string{"shellcheck-v" + version + "/shellcheck": "shellcheck " + version + " for " + string(p),
			"shellcheck-v" + version + "/README.txt": "read me"})
		f.release(e.GitHub, "v"+version, name, body, keep)
	}
	return e
}

// pinOf reads a pin a test gives.
func pinOf(t *testing.T, text string) sources.Pin {
	t.Helper()
	pin, err := sources.ParsePin(text)
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

// resolveKit locks a pin from an entry, as a source of the kind kit reads it.
func resolveKit(t *testing.T, releases ports.Releases, downloads ports.Downloads, pin string, e sources.Template,
	unconfirmed bool) (Locked, error) {
	t.Helper()
	p := pinOf(t, pin)
	return Resolve(ctx, releases, downloads, p, sources.Read{Kind: "kit", Digest: "sha256:0"}, e.At(p.Version), unconfirmed)
}

func TestKitYmlOfTheFirstShapeIsWrittenAnewByTheLock(t *testing.T) {
	d := desk(t)
	d.Files.Write("/r/kit.yml", []byte("tools:\n  shellcheck: 0.11.0\n"), 0o644)
	r, err := Open(ctx, d)
	var first *sources.FirstShape
	if !errors.As(err, &first) || r.Rewritten != first.Text || len(r.Pins) != 1 {
		t.Fatalf("Open of kit.yml's first shape = %+v, %v; want the error, and the pins read from the new lines", r, err)
	}
	p, err := Relock(ctx, d, r, false)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := p.Doc(ctx)
	if doc.Steps[0].Does != "write kit.yml" || doc.Steps[0].Detail[0] != "writes each pin with its source, the shape kit.yml takes now" {
		t.Errorf("the lock's first step is %+v", doc.Steps[0])
	}
	apply(t, d, p)
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource+"tools:\n  - kit:shellcheck@0.11.0\n" {
		t.Errorf("kit.yml holds %q", yml)
	}
	if found := check(t, open(t, d)); len(found) != 0 {
		t.Errorf("after the lock, the check finds %+v", found)
	}
	d.Files.Write("/r/kit.yml", []byte("tools:\n  mine:\n    version: \"1\"\n    github: me/mine\n"), 0o644)
	if _, err := Open(ctx, d); err == nil || errors.As(err, &first) {
		t.Errorf("Open of a first shape whose new lines do not read gave %v", err)
	}
}

func TestPinWritesTheVersionAndKeepsTheRest(t *testing.T) {
	text := "# the repository's kit\n" + kitSource + "tools:\n  - kit:shellcheck@0.10.0 # older\n  - {pin: kit:lychee@1, install: x}\n"
	got, err := Repin(text, pinOf(t, "kit:shellcheck@0.11.0"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "# the repository's kit\n") || !strings.Contains(got, "- kit:shellcheck@0.11.0 # older") ||
		strings.Contains(got, "0.10.0") {
		t.Errorf("Repin gave %q", got)
	}
	if got, _ = Repin(got, pinOf(t, "kit:lychee@2")); !strings.Contains(got, "{pin: 'kit:lychee@2', install: x}") {
		t.Errorf("Repin of a pin with its install gave %q", got)
	}
	if got, _ = Repin(kitSource, pinOf(t, "kit:lychee@0.24.2")); got != kitSource+"tools:\n  - kit:lychee@0.24.2\n" {
		t.Errorf("Repin into a file with no tools: gave %q", got)
	}
	if got, _ = Repin("", pinOf(t, "kit:lychee@0.24.2")); got != "tools:\n  - kit:lychee@0.24.2\n" {
		t.Errorf("Repin into no file gave %q", got)
	}
	if got, _ = Repin("tools:\n  - {install: x}\n", pinOf(t, "kit:lychee@2")); got != "tools:\n  - {install: x}\n  - kit:lychee@2\n" {
		t.Errorf("Repin by an item that names no pin gave %q", got)
	}
	if got, _ = Repin("tools:\n  - kit:shellcheck@1\n", pinOf(t, "kit:lychee@2")); got != "tools:\n  - kit:shellcheck@1\n  - kit:lychee@2\n" {
		t.Errorf("Repin of another tool gave %q", got)
	}
	for _, text := range []string{"[a, b]\n", "tools: {a: 1}\n", "a: [\n"} {
		if _, err := Repin(text, pinOf(t, "kit:lychee@1")); err == nil {
			t.Errorf("Repin into %q gave no error", text)
		}
	}
}

func TestResolveRecordsBothDigestsForEveryPlatform(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	got, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false)
	if err != nil {
		t.Fatalf("Resolve gave the error %v", err)
	}
	if got.Pin != "kit:shellcheck@0.11.0" || got.Version != "0.11.0" || len(got.Files) != 4 ||
		!reflect.DeepEqual(got.Entry, e.At("0.11.0")) || got.Source.Kind != "kit" {
		t.Fatalf("Resolve = %+v", got)
	}
	file := got.Files["linux/amd64"]
	url := address("koalaman/shellcheck", "v0.11.0", "shellcheck-v0.11.0.linux.x86_64.tar.gz")
	want := LockedFile{URL: url, Digest: sha(f.files[url]), Programs: map[string]LockedProgram{"shellcheck": {
		Path: "shellcheck-v0.11.0/shellcheck", Digest: sha([]byte("shellcheck 0.11.0 for linux/amd64"))}}, Confirmed: []string{"github"}}
	if !reflect.DeepEqual(file, want) {
		t.Errorf("Resolve gave for linux/amd64 %+v; want %+v", file, want)
	}
}

func TestResolveRefusesADownloadGitHubsDigestDisagreesWith(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	url := address("koalaman/shellcheck", "v0.11.0", "shellcheck-v0.11.0.darwin.aarch64.tar.gz")
	f.digests[url] = sha([]byte("something else"))
	_, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false)
	if err == nil || !strings.Contains(err.Error(), "shellcheck-v0.11.0.darwin.aarch64.tar.gz") ||
		!strings.Contains(err.Error(), "GitHub keeps "+f.digests[url]) {
		t.Errorf("Resolve gave the error %v; want one that names the file and both digests", err)
	}
}

// lychee is an entry that names a file of checksums, as lychee's does, with each file's checksum in the forge.
func lychee(t *testing.T, f *forge, wrong bool) sources.Template {
	t.Helper()
	e := sources.Template{GitHub: "lycheeverse/lychee", Tag: "lychee-v{version}", Program: "{dir}/lychee", Checksums: "{file}.sha256",
		Files: map[sources.Platform]string{}}
	for _, p := range sources.Platforms {
		name := "lychee-" + strings.ReplaceAll(string(p), "/", "-") + ".zip"
		e.Files[p] = name
		body := zipped(t, map[string]string{"lychee-" + strings.ReplaceAll(string(p), "/", "-") + "/lychee": "lychee for " + string(p)})
		f.release(e.GitHub, "lychee-v0.24.2", name, body, false)
		sum := strings.TrimPrefix(sha(body), "sha256:")
		if wrong {
			sum = strings.Repeat("0", 64)
		}
		f.release(e.GitHub, "lychee-v0.24.2", name+".sha256", []byte(sum+"  "+name+"\n"), false)
	}
	return e
}

func TestResolveTakesThePublishedChecksum(t *testing.T) {
	f := newForge()
	got, err := resolveKit(t, f, f, "kit:lychee@0.24.2", lychee(t, f, false), false)
	if err != nil {
		t.Fatalf("Resolve gave the error %v", err)
	}
	if file := got.Files["darwin/arm64"]; !reflect.DeepEqual(file.Confirmed, []string{"published"}) ||
		file.Programs["lychee"].Path != "lychee-darwin-arm64/lychee" {
		t.Errorf("Resolve gave for darwin/arm64 %+v; want it confirmed by the published checksum", file)
	}
}

func TestResolveRefusesADownloadThePublishedChecksumDisagreesWith(t *testing.T) {
	f := newForge()
	_, err := resolveKit(t, f, f, "kit:lychee@0.24.2", lychee(t, f, true), false)
	if err == nil || !strings.Contains(err.Error(), "lychee publishes sha256:0000") {
		t.Errorf("Resolve gave the error %v; want one that says what lychee publishes", err)
	}
}

func TestResolveRefusesAChecksumFileThatNamesNoChecksum(t *testing.T) {
	f := newForge()
	e := lychee(t, f, false)
	for _, p := range sources.Platforms {
		f.files[address(e.GitHub, "lychee-v0.24.2", e.Files[p]+".sha256")] = []byte("no checksum here\n")
	}
	if _, err := resolveKit(t, f, f, "kit:lychee@0.24.2", e, false); err == nil || !strings.Contains(err.Error(), "holds no checksum") {
		t.Errorf("Resolve gave the error %v; want one that says the file holds no checksum", err)
	}
	f.files[address(e.GitHub, "lychee-v0.24.2", e.Files["darwin/arm64"]+".sha256")] = nil
	delete(f.files, address(e.GitHub, "lychee-v0.24.2", e.Files["darwin/arm64"]+".sha256"))
	if _, err := resolveKit(t, f, f, "kit:lychee@0.24.2", e, false); err == nil || !strings.Contains(err.Error(), ".sha256") {
		t.Errorf("Resolve gave the error %v; want one that names the missing checksum file", err)
	}
}

func TestResolveRefusesADigestNothingConfirms(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.10.0", false)
	_, err := resolveKit(t, f, f, "kit:shellcheck@0.10.0", e, false)
	if err == nil || !strings.Contains(err.Error(), "nothing confirms") || !strings.Contains(err.Error(), "--unconfirmed") {
		t.Errorf("Resolve gave the error %v; want one that says nothing confirms it, and names --unconfirmed", err)
	}
	got, err := resolveKit(t, f, f, "kit:shellcheck@0.10.0", e, true)
	if err != nil || len(got.Files["linux/arm64"].Confirmed) != 0 {
		t.Errorf("Resolve with unconfirmed = %+v, %v; want the file pinned, confirmed by nothing", got.Files["linux/arm64"], err)
	}
}

func TestResolveRefusesAnArchiveWithoutTheProgram(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	e.Program = "elsewhere/shellcheck"
	_, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false)
	if err == nil || !strings.Contains(err.Error(), "holds no elsewhere/shellcheck") {
		t.Errorf("Resolve gave the error %v; want one that names the path", err)
	}
	for _, name := range []string{"..", ".hidden", "a b"} {
		e.Program = "shellcheck-v0.11.0/" + name
		if _, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false); err == nil || !strings.Contains(err.Error(), "is no name for a program") {
			t.Errorf("Resolve of a program named %q gave %v; want it refused", name, err)
		}
	}
	e.Program = "shellcheck-v0.11.0/shellcheck"
	entry := e.At("0.11.0")
	delete(entry.Files, "linux/arm64")
	if _, err := Resolve(ctx, f, f, pinOf(t, "kit:shellcheck@0.11.0"), sources.Read{}, entry, false); err == nil ||
		!strings.Contains(err.Error(), "for linux/arm64: the source gives no file for it") {
		t.Errorf("Resolve of an entry with no file for a platform gave %v", err)
	}
}

func TestResolveSaysWhatTheForgeSays(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	if _, err := resolveKit(t, f, f, "kit:shellcheck@9.9.9", e, false); err == nil || !strings.Contains(err.Error(), "has no release v9.9.9") {
		t.Errorf("Resolve of a version with no release gave %v", err)
	}
	url := address("koalaman/shellcheck", "v0.11.0", "shellcheck-v0.11.0.linux.aarch64.tar.gz")
	f.files[url] = []byte("not gzip")
	f.digests[url] = sha(f.files[url])
	if _, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false); err == nil {
		t.Error("Resolve of a file that is no archive gave no error")
	}
}

type failingDownloads struct{}

func (failingDownloads) Get(context.Context, string, int64) ([]byte, error) {
	return nil, errors.New("offline")
}

func TestResolveSaysADownloadThatFails(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	if _, err := resolveKit(t, f, failingDownloads{}, "kit:shellcheck@0.11.0", e, false); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("Resolve gave %v; want offline", err)
	}
}

func TestArchiveReadsTarGzAndZip(t *testing.T) {
	for _, c := range []struct {
		name string
		body []byte
	}{
		{"a.tar.gz", tgz(t, map[string]string{"d/p": "program", "d/q": "other"})},
		{"a.zip", zipped(t, map[string]string{"d/q": "other", "d/p": "program"})},
	} {
		got, err := extract(c.name, c.body, "d/p")
		if err != nil || string(got) != "program" {
			t.Errorf("extract(%s) = %q, %v; want the program", c.name, got, err)
		}
	}
	if _, err := extract("a.tar.xz", nil, "p"); err == nil || !strings.Contains(err.Error(), ".tar.gz and .zip") {
		t.Errorf("extract of a .tar.xz gave %v; want one that names what kit reads", err)
	}
	if _, err := extract("a.zip", []byte("not a zip"), "p"); err == nil {
		t.Error("extract of a broken zip gave no error")
	}
	broken := tgz(t, map[string]string{"d/p": "program"})
	if _, err := extract("a.tar.gz", broken[:len(broken)/2], "d/p"); err == nil {
		t.Error("extract of a broken tar.gz gave no error")
	}
	if _, err := extract("a.zip", zipped(t, map[string]string{"d/q": "x"}), "d/p"); err == nil ||
		!strings.Contains(err.Error(), "holds no d/p") {
		t.Errorf("extract of a zip without the program gave %v", err)
	}
}

func TestResolveReadsTheReleaseOnce(t *testing.T) {
	f := newForge()
	if _, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", shellcheck(t, f, "0.11.0", true), false); err != nil || f.asked != 1 {
		t.Errorf("Resolve read the release %d times, and gave %v; want once", f.asked, err)
	}
	f = newForge()
	if _, err := resolveKit(t, f, f, "kit:lychee@0.24.2", lychee(t, f, false), false); err != nil || f.asked != 1 {
		t.Errorf("Resolve with checksums read the release %d times, and gave %v; want once", f.asked, err)
	}
}

func TestResolveRefusesAFileTheReleaseDoesNotHold(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	delete(f.files, address("koalaman/shellcheck", "v0.11.0", "shellcheck-v0.11.0.linux.aarch64.tar.gz"))
	_, err := resolveKit(t, f, f, "kit:shellcheck@0.11.0", e, false)
	if err == nil || !strings.Contains(err.Error(), "for linux/arm64: github: koalaman/shellcheck v0.11.0 has no file") {
		t.Errorf("Resolve gave %v; want the file it lacks named", err)
	}
}

// elsewhere is a forge that gives the address of every file of a release at another host.
type elsewhere struct{ *forge }

func (e elsewhere) Assets(ctx context.Context, repo, tag string) (map[string]ports.Asset, error) {
	assets, err := e.forge.Assets(ctx, repo, tag)
	for name, a := range assets {
		a.URL = strings.Replace(a.URL, "https://github.com/", "https://example.com/", 1)
		assets[name] = a
	}
	return assets, err
}

func TestResolveRefusesAnAddressThatIsNoFileOfTheRelease(t *testing.T) {
	f := newForge()
	e := shellcheck(t, f, "0.11.0", true)
	_, err := resolveKit(t, elsewhere{f}, f, "kit:shellcheck@0.11.0", e, false)
	if err == nil || !strings.Contains(err.Error(), "https://example.com/") || !strings.Contains(err.Error(), "not that of a file of the release") {
		t.Errorf("Resolve gave %v; want the address refused", err)
	}
	for address, want := range map[string]bool{
		"https://github.com/o/r/releases/download/v1/a.tar.gz":          true,
		"https://github.com/o/r/releases/download/v1/a%20b.tar.gz":      false,
		"http://github.com/o/r/releases/download/v1/a.tar.gz":           false,
		"https://github.com/o/r/releases/download/v1/a.tar.gz?x=1":      false,
		"https://github.com/o/other/releases/download/v1/a.tar.gz":      false,
		"https://github.com/o/r/releases/download/v1/../v2/a.tar.gz":    false,
		"https://github.com.example.com/o/r/releases/download/v1/a.tar": false,
		"::": false,
	} {
		if got := released(address, "o/r", "v1", "a.tar.gz"); got != want {
			t.Errorf("released(%s) = %v; want %v", address, got, want)
		}
	}
}

func TestResolveTakesAFileOfChecksumsTheReleaseShares(t *testing.T) {
	f := newForge()
	e := lychee(t, f, false)
	e.Checksums = "checksums-{version}.txt"
	var sums []string
	for _, p := range sources.Platforms {
		sums = append(sums, strings.TrimPrefix(sha(f.files[address(e.GitHub, "lychee-v0.24.2", e.Files[p])]), "sha256:")+" *"+e.Files[p])
	}
	f.release(e.GitHub, "lychee-v0.24.2", "checksums-0.24.2.txt", []byte(strings.Join(sums, "\n")+"\n"), false)
	got, err := resolveKit(t, f, f, "kit:lychee@0.24.2", e, false)
	if err != nil || !reflect.DeepEqual(got.Files["linux/amd64"].Confirmed, []string{"published"}) {
		t.Errorf("Resolve = %+v, %v; want each file confirmed by the release's one file of checksums", got.Files["linux/amd64"], err)
	}
	// A line with no name, in a file the release shares, says nothing of which file it is the checksum of.
	f.files[address(e.GitHub, "lychee-v0.24.2", "checksums-0.24.2.txt")] = []byte(strings.Fields(sums[0])[0] + "\n")
	if _, err := resolveKit(t, f, f, "kit:lychee@0.24.2", e, false); err == nil || !strings.Contains(err.Error(), "holds no checksum") {
		t.Errorf("Resolve of a shared file of checksums whose line names no file gave %v", err)
	}
	if err := data.Decode(data.Source{Name: "kit.yml", Text: []byte("sources:\n  mine:\n    kind: github\n    entries:\n" +
		"      o/r:\n        tag: v{version}\n" +
		"        files: {darwin/arm64: a.zip, darwin/amd64: a.zip, linux/arm64: a.zip, linux/amd64: a.zip}\n" +
		"        program: p\n        checksums: checksums.txt\n")}, "kit", &struct{}{}); err != nil {
		t.Errorf("kit.yml with a file of checksums the release shares gave %v", err)
	}
	if err := data.Decode(data.Source{Name: "kit.yml", Text: []byte("sources:\n  mine:\n    kind: github\n    entries:\n" +
		"      o/r:\n        tag: v{version}\n" +
		"        files: {darwin/arm64: a.zip, darwin/amd64: a.zip, linux/arm64: a.zip, linux/amd64: a.zip}\n" +
		"        program: p\n        checksums: ../../other/r/x.txt\n")}, "kit", &struct{}{}); err == nil {
		t.Error("kit.yml took a file of checksums named by a path, which could lead out of the release")
	}
}

func TestResolveRefusesMoreThanKitTakes(t *testing.T) {
	for _, c := range []struct {
		limit *int64
		entry func(*testing.T, *forge) sources.Template
		pin   string
	}{
		{&fileLimit, func(t *testing.T, f *forge) sources.Template { return shellcheck(t, f, "0.11.0", true) }, "kit:shellcheck@0.11.0"},
		{&checksumLimit, func(t *testing.T, f *forge) sources.Template { return lychee(t, f, false) }, "kit:lychee@0.24.2"},
	} {
		was := *c.limit
		*c.limit = 10
		f := newForge()
		_, err := resolveKit(t, f, f, c.pin, c.entry(t, f), false)
		*c.limit = was
		if err == nil || !strings.Contains(err.Error(), "holds more than 10 bytes") {
			t.Errorf("Resolve of %s past the limit gave %v; want it refused", c.pin, err)
		}
	}
}

// entries gives a .tar.gz that holds one entry at d/p, of the kind given, with no bytes of its own.
func entries(t *testing.T, flag byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	h := &tar.Header{Name: "d/p", Mode: 0o755, Typeflag: flag, Linkname: "d/q"}
	if flag == tar.TypeDir {
		h.Name = "d/p/"
	}
	if err := w.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

func TestArchiveTakesAProgramThatIsAFileAlone(t *testing.T) {
	for flag, said := range map[byte]string{tar.TypeSymlink: "as a link", tar.TypeLink: "as a hard link",
		tar.TypeDir: "as a directory", tar.TypeFifo: "as a special file"} {
		program := "d/p"
		if flag == tar.TypeDir {
			program = "d/p/"
		}
		if _, err := extract("a.tar.gz", entries(t, flag), program); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("extract of a tar's entry of kind %q gave %v; want %q", flag, err, said)
		}
	}
	for mode, said := range map[fs.FileMode]string{fs.ModeSymlink | 0o777: "as a link", fs.ModeDir | 0o755: "as a directory",
		fs.ModeNamedPipe | 0o644: "as a special file"} {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		h := &zip.FileHeader{Name: "d/p"}
		h.SetMode(mode)
		f, _ := w.CreateHeader(h)
		f.Write([]byte("d/q"))
		w.Close()
		if _, err := extract("a.zip", b.Bytes(), "d/p"); err == nil || !strings.Contains(err.Error(), said) {
			t.Errorf("extract of a zip's entry of mode %v gave %v; want %q", mode, err, said)
		}
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	raw, _ := w.CreateRaw(&zip.FileHeader{Name: "d/p", Method: 99})
	raw.Write([]byte("x"))
	w.Close()
	if _, err := extract("a.zip", b.Bytes(), "d/p"); err == nil || !strings.HasPrefix(err.Error(), "a.zip: ") {
		t.Errorf("extract of a zip compressed in a way Go does not read gave %v", err)
	}
	// Bytes that do not compress, so that cutting the archive's end cuts the program.
	var noise strings.Builder
	for i := 0; i < 200; i++ {
		noise.WriteString(sha([]byte{byte(i)}))
	}
	cut := tgz(t, map[string]string{"d/p": noise.String()})
	if _, err := extract("a.tar.gz", cut[:len(cut)-2000], "d/p"); err == nil || !strings.Contains(err.Error(), "a.tar.gz: d/p: ") {
		t.Errorf("extract of a tar.gz cut off inside the program gave %v", err)
	}
	was := programLimit
	programLimit = 3
	defer func() { programLimit = was }()
	if _, err := extract("a.tar.gz", tgz(t, map[string]string{"d/p": "four"}), "d/p"); err == nil ||
		!strings.Contains(err.Error(), "more than 3 bytes") {
		t.Errorf("extract of a program past the limit gave %v", err)
	}
}

func TestResolveTakesAFileOfChecksumsOnlyFromTheRelease(t *testing.T) {
	// A file of checksums confirms a download only where the release holds it, as the file it confirms is: one from
	// anywhere else confirms whatever its maker likes.
	f := newForge()
	p := pinOf(t, "kit:lychee@0.24.2")
	e := lychee(t, f, false).At(p.Version)
	file := e.Files["linux/amd64"]
	f.files["https://example.com/sums.sha256"] = f.files[file.Checksums]
	file.Checksums = "https://example.com/sums.sha256"
	e.Files["linux/amd64"] = file
	_, err := Resolve(ctx, f, f, p, sources.Read{Kind: "kit"}, e, false)
	if err == nil || !strings.Contains(err.Error(), "for linux/amd64: the file of checksums https://example.com/sums.sha256 is no file of lycheeverse/lychee lychee-v0.24.2") {
		t.Errorf("Resolve gave %v; want the file of checksums refused", err)
	}
}
