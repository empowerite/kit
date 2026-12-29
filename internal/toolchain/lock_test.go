package toolchain

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/sources"
)

// kitSource is the lines of kit.yml that name kit's own list as the source kit.
const kitSource = "sources:\n  kit:\n    kind: kit\n"

// kitOpened gives the sources a kit.yml of kitSource opens, reading the forge given.
func kitOpened(t *testing.T, f *forge) map[string]sources.Source {
	t.Helper()
	open, err := sources.Open([]sources.Config{{Name: "kit", Kind: "kit"}}, sources.Desk{Releases: f, Downloads: f})
	if err != nil {
		t.Fatal(err)
	}
	return open
}

// locked gives the lock that kit tools lock makes of kit:shellcheck@0.11.0, and the sources it was made from.
func locked(t *testing.T) (Lock, map[string]sources.Source) {
	t.Helper()
	f := newForge()
	shellcheck(t, f, "0.11.0", true)
	open := kitOpened(t, f)
	pin := pinOf(t, "kit:shellcheck@0.11.0")
	read, _ := open["kit"].Read(ctx, pin.ID)
	e, _ := open["kit"].Entry(ctx, pin.ID, pin.Version)
	l, err := Resolve(ctx, f, f, pin, read, e, false)
	if err != nil {
		t.Fatal(err)
	}
	return Lock{Version: 2, Pins: map[string]Locked{pin.Key(): l}}, open
}

// check gives what CheckLock finds of a repository's pins and lock.
func check(t *testing.T, r Repo) []Finding {
	t.Helper()
	found, err := CheckLock(ctx, r.Sources, r.Pins, r.Lock)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// checkPins gives what CheckLock finds of pins against a lock.
func checkPins(t *testing.T, open map[string]sources.Source, lock Lock, pins ...string) []Finding {
	t.Helper()
	var each []sources.Pin
	for _, text := range pins {
		each = append(each, pinOf(t, text))
	}
	return check(t, Repo{Sources: open, Pins: each, Lock: lock})
}

func TestLockJSONIsStable(t *testing.T) {
	lock, _ := locked(t)
	text := lock.JSON()
	if again := lock.JSON(); string(again) != string(text) || !strings.HasSuffix(string(text), "}\n") {
		t.Errorf("JSON is not stable, or has no final newline: %s", text)
	}
	back, err := ReadLock(text)
	if err != nil {
		t.Fatalf("ReadLock gave the error %v", err)
	}
	if string(back.JSON()) != string(text) {
		t.Errorf("ReadLock(JSON()) gave back %s", back.JSON())
	}
	for _, want := range []string{"{\n  \"version\": 2,\n  \"pins\": {\n    \"kit:shellcheck\": {\n      \"pin\": \"kit:shellcheck@0.11.0\",",
		`"programs": {`, `"shellcheck": {`, `"path": "shellcheck-v0.11.0/shellcheck",`, `"source": {`, `"release": {`} {
		if !strings.Contains(string(text), want) {
			t.Errorf("the lock says %s; want %q in it", text, want)
		}
	}
}

func TestReadLockSaysTheLineOfWhatIsWrong(t *testing.T) {
	_, err := ReadLock([]byte("{\n  \"version\": 2,\n  \"pins\": {\n    \"kit:x\": {\"version\": 1}\n  }\n}\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "kit.lock:4: ") || !strings.HasSuffix(err.Error(), ": kit tools lock makes it again") {
		t.Errorf("ReadLock gave the error %v; want one at kit.lock:4", err)
	}
	if lock, err := ReadLock(nil); err != nil || lock.Version != 2 || len(lock.Pins) != 0 {
		t.Errorf("ReadLock of no file = %+v, %v; want an empty lock", lock, err)
	}
	for _, text := range []string{`{"version": 2, "pins": {"kit:../x": {}}}`, `{"version": 2, "pins": {"x": {}}}`} {
		if _, err := ReadLock([]byte(text)); err == nil {
			t.Errorf("ReadLock took %s", text)
		}
	}
	lock, _ := locked(t)
	if _, err := ReadLock([]byte(strings.Replace(string(lock.JSON()), `"version": "0.11.0"`, `"version": "../0.11.0"`, 1))); err == nil {
		t.Error("ReadLock took a version that is no version")
	}
	text := strings.Replace(string(lock.JSON()), `"shellcheck": {`, `"../../.git/hooks/pre-commit": {`, 1)
	if _, err := ReadLock([]byte(text)); err == nil {
		t.Error("ReadLock took a program whose name leaves .kit/bin")
	}
}

func TestReadLockOfTheFirstShapeIsALockToMakeAgain(t *testing.T) {
	lock, err := ReadLock([]byte(`{"tools": {"shellcheck": {"version": "0.11.0"}}}`))
	if err != nil || lock.Version != 1 || len(lock.Pins) != 0 {
		t.Fatalf("ReadLock of the first shape = %+v, %v; want a lock of version 1 that holds no pin", lock, err)
	}
	_, open := locked(t)
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"), "kit.lock is of its first shape, keyed by tools' names")
}

func finds(t *testing.T, findings []Finding, want ...string) {
	t.Helper()
	if len(findings) != len(want) {
		t.Fatalf("CheckLock found %+v; want %d findings", findings, len(want))
	}
	for i, w := range want {
		if !strings.Contains(findings[i].What, w) || findings[i].Fix == "" || findings[i].Why == "" {
			t.Errorf("finding %d is %+v; want one that says %q, why, and the fix", i, findings[i], w)
		}
	}
}

func TestCheckLockHoldsEachPinToItsLockedEntry(t *testing.T) {
	lock, open := locked(t)
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"))
	finds(t, checkPins(t, open, lock, "kit:lychee@1", "kit:shellcheck@0.12.0"),
		"kit.lock holds no kit:lychee", "kit.lock holds kit:shellcheck@0.11.0, and kit.yml pins kit:shellcheck@0.12.0")
	finds(t, checkPins(t, open, lock), "kit.lock holds kit:shellcheck, which kit.yml does not pin")
}

func TestCheckLockFindsAToolItsSourceDoesNotHold(t *testing.T) {
	lock, open := locked(t)
	finds(t, checkPins(t, open, lock, "kit:mystery@1", "kit:shellcheck@0.11.0"), "kit's list holds no mystery")
}

func TestCheckLockFindsALockMadeFromAnotherEntry(t *testing.T) {
	lock, open := locked(t)
	l := lock.Pins["kit:shellcheck"]
	l.Source.Digest = "sha256:0"
	lock.Pins["kit:shellcheck"] = l
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock was made from what the source kit held of shellcheck then, and it holds another entry now")
	lock, open = locked(t)
	l = lock.Pins["kit:shellcheck"]
	f := l.Entry.Files["linux/amd64"]
	f.Format = "zip"
	l.Entry.Files["linux/amd64"] = f
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock was made from what the source kit held of shellcheck then, and it holds another entry now")
}

func TestCheckLockFindsAMissingPlatformOrDigest(t *testing.T) {
	lock, open := locked(t)
	l := lock.Pins["kit:shellcheck"]
	delete(l.Files, "darwin/amd64")
	l.Files["linux/arm64"].Programs["shellcheck"] = LockedProgram{Path: "shellcheck-v0.11.0/shellcheck"}
	f := l.Files["linux/amd64"]
	f.Tree = ""
	l.Files["linux/amd64"] = f
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock holds no file of kit:shellcheck for darwin/amd64",
		"kit.lock holds no digest of kit:shellcheck's program shellcheck for linux/arm64",
		"kit.lock holds no digest of kit:shellcheck's tree for linux/amd64")
}

func TestCheckLockHoldsEachFileToTheOneItsEntryNames(t *testing.T) {
	// Its digest holds a file to its bytes; the check holds it to where its entry says it comes from, and to the
	// programs in it, so that a lock edited to fetch elsewhere, or to run something else, fails before any fetch.
	lock, open := locked(t)
	l := lock.Pins["kit:shellcheck"]
	f := l.Files["linux/amd64"]
	f.URL = "https://example.com/shellcheck.tar.gz"
	l.Files["linux/amd64"] = f
	l.Files["darwin/arm64"].Programs["shellcheck"] = LockedProgram{"shellcheck-v0.11.0/README.txt", "sha256:0"}
	l.Files["linux/arm64"].Programs["readme"] = LockedProgram{"shellcheck-v0.11.0/README.txt", "sha256:0"}
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock runs kit:shellcheck's program shellcheck for darwin/arm64 from shellcheck-v0.11.0/README.txt in its file, and its entry names shellcheck-v0.11.0/shellcheck",
		"kit.lock runs kit:shellcheck's program readme for linux/arm64, which its entry does not name",
		"kit.lock fetches kit:shellcheck for linux/amd64 from https://example.com/shellcheck.tar.gz, which is not the file its entry names")
}

func TestCheckLockSaysWhatTheSourceCannotRead(t *testing.T) {
	lock, _ := locked(t)
	if _, err := CheckLock(ctx, map[string]sources.Source{"kit": broken{}}, []sources.Pin{pinOf(t, "kit:shellcheck@0.11.0")}, lock); err == nil ||
		err.Error() != "the source is away" {
		t.Errorf("CheckLock with a source that cannot be read gave %v", err)
	}
	if _, err := CheckLock(ctx, map[string]sources.Source{"kit": broken{read: true}}, []sources.Pin{pinOf(t, "kit:shellcheck@0.11.0")}, lock); err == nil ||
		err.Error() != "the source is away" {
		t.Errorf("CheckLock with a source whose entries cannot be read gave %v", err)
	}
}

// broken is a source that cannot be read: not at all, or, where read is true, for its entries alone.
type broken struct{ read bool }

func (broken) Name() string { return "kit" }
func (broken) Kind() string { return "kit" }
func (b broken) Read(context.Context, string) (sources.Read, error) {
	if b.read {
		return sources.Read{}, nil
	}
	return sources.Read{}, errors.New("the source is away")
}
func (broken) Versions(context.Context, string) ([]string, error) {
	return nil, errors.New("the source is away")
}
func (broken) Entry(context.Context, string, string) (sources.Entry, error) {
	return sources.Entry{}, errors.New("the source is away")
}

func TestCheckLockHoldsTheLockedVersionToThePin(t *testing.T) {
	// The version a lock fetches is its own field, beside the pin it was made from: the two must agree, or the lock
	// names one version and fetches another.
	lock, open := locked(t)
	l := lock.Pins["kit:shellcheck"]
	l.Version = "0.10.0"
	lock.Pins["kit:shellcheck"] = l
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock holds kit:shellcheck@0.11.0 at 0.10.0, and kit.yml pins kit:shellcheck@0.11.0")
	// An exact pin allows itself alone, and never a version it is a prefix of.
	l.Version = "0.11.0.1"
	lock.Pins["kit:shellcheck"] = l
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock holds kit:shellcheck@0.11.0 at 0.11.0.1, and kit.yml pins kit:shellcheck@0.11.0")
}

func TestCheckLockRefusesTwoPinsWithOneProgram(t *testing.T) {
	// kit links each program in .kit/bin by its name, so two pins whose programs share a name would run whichever
	// one kit took first.
	lock, open := locked(t)
	lock.Pins["kit:other"] = lock.Pins["kit:shellcheck"]
	finds(t, checkPins(t, open, lock, "kit:shellcheck@0.11.0"),
		"kit.lock holds kit:other, which kit.yml does not pin", "the program shellcheck is both kit:other's and kit:shellcheck's")
	if err := oneEach(lock); err == nil || err.Error() != "the program shellcheck is both kit:other's and kit:shellcheck's: "+
		"kit links each program in .kit/bin by its name, so one name is one pin's" {
		t.Errorf("oneEach gave %v", err)
	}
	// A file system that does not tell case apart, as macOS's, takes Shellcheck for shellcheck.
	other := lock.Pins["kit:shellcheck"]
	other.Files = map[sources.Platform]LockedFile{"linux/amd64": {Programs: map[string]LockedProgram{"Shellcheck": {}}}}
	lock.Pins["kit:other"] = other
	if err := oneEach(lock); err == nil || !strings.HasPrefix(err.Error(), "the programs Shellcheck, of kit:other, and shellcheck, of kit:shellcheck, "+
		"are one name where case is not told apart") {
		t.Errorf("oneEach of names apart only by case gave %v", err)
	}
	one := Locked{Files: map[sources.Platform]LockedFile{"linux/amd64": {Programs: map[string]LockedProgram{"a": {}, "A": {}}}}}
	if err := oneEach(Lock{Pins: map[string]Locked{"kit:one": one}}); err == nil || !strings.HasPrefix(err.Error(), "the programs A, of kit:one, and a, of kit:one,") {
		t.Errorf("oneEach of one pin's names apart only by case gave %v", err)
	}
}
