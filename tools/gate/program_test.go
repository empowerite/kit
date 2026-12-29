package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// lockOf writes a kit.lock whose pin names a program's digest, as shellcheck, for this machine's platform, and gives
// its path.
func lockOf(t *testing.T, pin string, program []byte) string {
	t.Helper()
	sum := sha256.Sum256(program)
	text := `{"version": 2, "pins": {"` + pin + `": {"version": "1", "files": {"` + runtime.GOOS + "/" + runtime.GOARCH +
		`": {"programs": {"shellcheck": {"path": "d/shellcheck", "digest": "sha256:` + hex.EncodeToString(sum[:]) + `"}}}}}}}`
	path := filepath.Join(t.TempDir(), "kit.lock")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// programAt writes a program to a file of the test's own, and gives its path.
func programAt(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shellcheck")
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func check(options ...string) (int, string) {
	var out bytes.Buffer
	code := run(options, strings.NewReader(""), &out, at(0))
	return code, out.String()
}

func TestProgramIsJudgedByItsPin(t *testing.T) {
	program := programAt(t, "the program")
	code, out := check("--program="+program, "--pin=kit:shellcheck", "--lock="+lockOf(t, "kit:shellcheck", []byte("the program")))
	if code != 0 || out != "gate: kit:shellcheck: ok: "+program+" is the program shellcheck kit.lock names\n" {
		t.Errorf("run = %d, %q", code, out)
	}
}

func TestTheJudgeRefusesAProgramWhoseDigestTheLockDoesNotHold(t *testing.T) {
	program := programAt(t, "another program")
	code, out := check("--program="+program, "--pin=kit:shellcheck", "--lock="+lockOf(t, "kit:shellcheck", []byte("the program")))
	if code != 1 || !strings.HasPrefix(out, "gate: kit:shellcheck: refused: "+program+" has the digest sha256:") ||
		!strings.Contains(out, ", and kit.lock names sha256:") {
		t.Errorf("run = %d, %q", code, out)
	}
}

func TestTheJudgeCannotJudgeWhatItCannotRead(t *testing.T) {
	program := programAt(t, "the program")
	lock := lockOf(t, "kit:shellcheck", []byte("the program"))
	other := filepath.Join(filepath.Dir(program), "lychee")
	os.WriteFile(other, []byte("the program"), 0o755)
	for _, c := range []struct {
		options []string
		want    string
	}{
		{[]string{"--program=" + program, "--pin=kit:shellcheck"}, "usage: gate --program=<path> --pin=<source:id> --lock=<kit.lock>"},
		{[]string{"--program=/none", "--pin=kit:shellcheck", "--lock=" + lock}, "gate: kit:shellcheck: open /none"},
		{[]string{"--program=" + program, "--pin=kit:shellcheck", "--lock=/none"}, "gate: kit:shellcheck: open /none"},
		{[]string{"--program=" + program, "--pin=kit:lychee", "--lock=" + lock},
			"gate: kit:lychee: kit.lock holds no program shellcheck of kit:lychee for " + runtime.GOOS},
		{[]string{"--program=" + other, "--pin=kit:shellcheck", "--lock=" + lock},
			"gate: kit:shellcheck: kit.lock holds no program lychee of kit:shellcheck for " + runtime.GOOS},
		{[]string{"--program=" + program, "--pin=kit:shellcheck", "--lock=" + programAt(t, "not json")}, "gate: kit:shellcheck: kit.lock: "},
	} {
		code, out := check(c.options...)
		if code != 2 || !strings.HasPrefix(out, c.want) {
			t.Errorf("run(%q) = %d, %q; want 2 and %q", c.options, code, out, c.want)
		}
	}
}
