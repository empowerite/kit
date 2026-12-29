package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// hexOf gives the sha256 of bytes, in hex.
func hexOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// lockOf writes a kit.lock whose pin names a tree's digest, as shellcheck's, for this machine's platform, and gives
// its path.
func lockOf(t *testing.T, pin, tree string) string {
	t.Helper()
	text := `{"version": 2, "pins": {"` + pin + `": {"version": "1", "files": {"` + runtime.GOOS + "/" + runtime.GOARCH +
		`": {"tree": "` + tree + `"}}}}}`
	path := filepath.Join(t.TempDir(), "kit.lock")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// treeAt lays a tree out as kit's cache holds one, read-only, in a folder of the test's own, and gives the folder and
// the digest kit's lock gives it: one line a node, sorted by path, a file with its mode and its sha256, a link with
// where it leads.
func treeAt(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	for path, body := range map[string]string{"d/prog": "program", "d/README": "read me", "d.txt": "beside"} {
		mode := os.FileMode(0o444)
		if path == "d/prog" {
			mode = 0o555
		}
		os.MkdirAll(filepath.Join(dir, filepath.Dir(path)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	os.Symlink("../d/prog", filepath.Join(dir, "d", "bin"))
	// d.txt sorts before d/README, as '.' comes before '/', though a walk of the folders meets d first.
	text := "file 0444 " + hexOf("beside") + " d.txt\n" +
		"file 0444 " + hexOf("read me") + " d/README\n" +
		"link d/bin -> ../d/prog\n" +
		"file 0555 " + hexOf("program") + " d/prog\n"
	return dir, "sha256:" + hexOf(text)
}

func check(options ...string) (int, string) {
	var out bytes.Buffer
	code := run(options, strings.NewReader(""), &out, at(0))
	return code, out.String()
}

func TestTreeIsJudgedWhole(t *testing.T) {
	dir, digest := treeAt(t)
	code, out := check("--tree="+dir, "--pin=kit:shellcheck", "--lock="+lockOf(t, "kit:shellcheck", digest))
	if code != 0 || out != "gate: kit:shellcheck: ok: "+dir+" is the tree kit.lock names\n" {
		t.Errorf("run = %d, %q", code, out)
	}
}

func TestATreeWithAChangedFileIsRefused(t *testing.T) {
	for what, change := range map[string]func(dir string){
		"a file changed": func(dir string) {
			os.Chmod(filepath.Join(dir, "d/README"), 0o644)
			os.WriteFile(filepath.Join(dir, "d/README"), []byte("x"), 0o644)
		},
		"a mode changed": func(dir string) { os.Chmod(filepath.Join(dir, "d/README"), 0o555) },
		"a file added":   func(dir string) { os.WriteFile(filepath.Join(dir, "d/added"), nil, 0o444) },
		"a link changed": func(dir string) {
			os.Remove(filepath.Join(dir, "d/bin"))
			os.Symlink("prog", filepath.Join(dir, "d/bin"))
		},
		"a file taken out": func(dir string) { os.Remove(filepath.Join(dir, "d.txt")) },
	} {
		dir, digest := treeAt(t)
		change(dir)
		code, out := check("--tree="+dir, "--pin=kit:shellcheck", "--lock="+lockOf(t, "kit:shellcheck", digest))
		if code != 1 || !strings.HasPrefix(out, "gate: kit:shellcheck: refused: "+dir+" has the digest sha256:") ||
			!strings.HasSuffix(out, ", and kit.lock names "+digest+"\n") {
			t.Errorf("with %s, run = %d, %q", what, code, out)
		}
	}
}

func TestTheJudgeCannotJudgeWhatItCannotRead(t *testing.T) {
	dir, digest := treeAt(t)
	lock := lockOf(t, "kit:shellcheck", digest)
	newline := t.TempDir()
	os.WriteFile(filepath.Join(newline, "a\nb"), nil, 0o444)
	unreadable := t.TempDir()
	os.WriteFile(filepath.Join(unreadable, "secret"), nil, 0o000)
	arrow := t.TempDir()
	os.WriteFile(filepath.Join(arrow, "a -> b"), nil, 0o444)
	forged := t.TempDir()
	os.Symlink("x\nfile 0555 0 y", filepath.Join(forged, "l"))
	bad := filepath.Join(t.TempDir(), "kit.lock")
	os.WriteFile(bad, []byte("not json"), 0o600)
	for _, c := range []struct {
		options []string
		want    string
	}{
		{[]string{"--tree=" + dir, "--pin=kit:shellcheck"}, "usage: gate --tree=<folder> --pin=<source:id> --lock=<kit.lock>"},
		{[]string{"--tree=/none", "--pin=kit:shellcheck", "--lock=" + lock}, "gate: kit:shellcheck: lstat /none"},
		{[]string{"--tree=" + dir, "--pin=kit:shellcheck", "--lock=/none"}, "gate: kit:shellcheck: open /none"},
		{[]string{"--tree=" + dir, "--pin=kit:lychee", "--lock=" + lock},
			"gate: kit:lychee: kit.lock holds no tree of kit:lychee for " + runtime.GOOS + "/" + runtime.GOARCH + "\n"},
		{[]string{"--tree=" + dir, "--pin=kit:shellcheck", "--lock=" + bad}, "gate: kit:shellcheck: kit.lock: "},
		{[]string{"--tree=" + newline, "--pin=kit:shellcheck", "--lock=" + lock},
			"gate: kit:shellcheck: " + newline + " holds \"a\\nb\", a name kit's digest of a tree cannot hold\n"},
		{[]string{"--tree=" + unreadable, "--pin=kit:shellcheck", "--lock=" + lock}, "gate: kit:shellcheck: open " + unreadable},
		{[]string{"--tree=" + arrow, "--pin=kit:shellcheck", "--lock=" + lock},
			"gate: kit:shellcheck: " + arrow + " holds \"a -> b\", a name kit's digest of a tree cannot hold\n"},
		{[]string{"--tree=" + forged, "--pin=kit:shellcheck", "--lock=" + lock},
			"gate: kit:shellcheck: " + filepath.Join(forged, "l") + " leads to \"x\\nfile 0555 0 y\", a name kit's digest of a tree cannot hold\n"},
	} {
		code, out := check(c.options...)
		if code != 2 || !strings.HasPrefix(out, c.want) {
			t.Errorf("run(%q) = %d, %q; want 2 and %q", c.options, code, out, c.want)
		}
	}
}

// pipe is what the system says of a named pipe: a special file, which a test the gate runs makes none of.
type pipe struct{}

func (pipe) Name() string       { return "pipe" }
func (pipe) Size() int64        { return 0 }
func (pipe) Mode() fs.FileMode  { return fs.ModeNamedPipe | 0o644 }
func (pipe) ModTime() time.Time { return time.Time{} }
func (pipe) IsDir() bool        { return false }
func (pipe) Sys() any           { return nil }

func TestTheJudgeTakesNoSpecialFile(t *testing.T) {
	if _, err := lineOf("/t/pipe", "pipe", pipe{}); err == nil || err.Error() != "/t/pipe is neither a file, a link, nor a folder" {
		t.Errorf("lineOf a named pipe gave %v", err)
	}
}
