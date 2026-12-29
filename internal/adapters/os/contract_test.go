package os

import (
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/ports"
)

// contract is what kit's code leans on of files: the machine's and the fake's are each held to it, so that what the
// tests prove with the fake holds of the machine's.
func contract(t *testing.T, f ports.Files, root string) {
	t.Helper()
	must(t, f.Write(root+"/d/file", []byte("x"), 0o444))
	must(t, f.Link("file", root+"/d/link"))
	if info, err := f.Stat(root + "/d/link"); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("Stat of a link = %v, %v; want a link, not what it leads to", info, err)
	}
	if info, err := f.Stat(root + "/d/file"); err != nil || info.Mode()&fs.ModeSymlink != 0 || info.Mode().Perm() != 0o444 {
		t.Errorf("Stat of a file = %v, %v; want a read-only file", info, err)
	}
	must(t, f.Write(root+"/empty", nil, 0o644))
	if got, err := f.Read(root + "/empty"); got == nil || len(got) != 0 || err != nil {
		t.Errorf("Read of an empty file = %v, %v; want no bytes, and not nil", got, err)
	}
	if got, err := f.Read(root + "/d/link"); err != nil || string(got) != "x" {
		t.Errorf("Read through a link = %q, %v", got, err)
	}
	if _, err := f.ReadLink(root + "/d/file"); err == nil {
		t.Error("ReadLink of a file gave no error")
	}
	if err := f.Write(root+"/d/file", nil, 0o644); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Write over a read-only file gave %v; want fs.ErrPermission", err)
	}
	if err := f.Link("x", root+"/d/link"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Link over a link gave %v; want fs.ErrExist", err)
	}
	for _, err := range []error{f.Remove(root + "/none"), func() error { _, err := f.Stat(root + "/none"); return err }(),
		func() error { _, err := f.Read(root + "/none"); return err }()} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("an act on nothing gave %v; want fs.ErrNotExist", err)
		}
	}
	if names, err := f.List(root + "/d"); len(names) != 2 || names[0] != "file" || names[1] != "link" || err != nil {
		t.Errorf("List = %q, %v; want file and link, sorted", names, err)
	}
	if _, err := f.List(root + "/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("List of nothing gave %v; want fs.ErrNotExist", err)
	}
	// A stamp holds while nothing changes the file, through a link as well, and a change to it changes the stamp. Two
	// changes within one tick of a coarse clock can stamp a file alike, which is why kit trusts no stamp that is new.
	stamp := func(path string) ports.Stamp {
		t.Helper()
		s, err := f.Stamp(path)
		if err != nil || s.Of == "" {
			t.Fatalf("Stamp(%s) = %v, %v", path, s, err)
		}
		return s
	}
	must(t, f.Write(root+"/s", []byte("same"), 0o644))
	first := stamp(root + "/s")
	must(t, f.Link("s", root+"/to-s"))
	if again, through := stamp(root+"/s"), stamp(root+"/to-s"); again != first || through != first {
		t.Errorf("Stamp gave %v, then %v, and %v through a link; want %v each time", first, again, through, first)
	}
	must(t, f.Write(root+"/s", []byte("other"), 0o644))
	if stamp(root+"/s").Of == first.Of {
		t.Error("Stamp after a write is the stamp before")
	}
	if _, err := f.Stamp(root + "/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stamp of nothing gave %v; want fs.ErrNotExist", err)
	}
	must(t, f.Remove(root+"/d/file"))
	must(t, f.Rename(root+"/d", root+"/e"))
	if _, err := f.Stat(root + "/e/link"); err != nil {
		t.Errorf("Rename did not move what the directory held: %v", err)
	}
	// A directory that holds something already is not replaced, so two who make one at once cannot both win.
	must(t, f.Write(root+"/f/other", nil, 0o644))
	if err := f.Rename(root+"/e", root+"/f"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Rename onto a directory that holds something gave %v; want fs.ErrExist", err)
	}
	// A directory made read-only takes nothing new, and gives nothing up, until it is made writable again; a file
	// in it that is writable still takes a write.
	must(t, f.Write(root+"/ro/file", nil, 0o644))
	must(t, f.Chmod(root+"/ro", 0o555))
	if info, err := f.Stat(root + "/ro"); err != nil || info.Mode() != fs.ModeDir|0o555 {
		t.Errorf("Stat of a directory made read-only = %v, %v", info, err)
	}
	for what, err := range map[string]error{
		"Write of a new file": f.Write(root+"/ro/new", nil, 0o644),
		"Write below it":      f.Write(root+"/ro/sub/new", nil, 0o644),
		"Link":                f.Link("file", root+"/ro/link"),
		"Remove":              f.Remove(root + "/ro/file"),
		"Rename out of it":    f.Rename(root+"/ro/file", root+"/moved"),
		"Rename into it":      f.Rename(root+"/f/other", root+"/ro/other"),
	} {
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s in a read-only directory gave %v; want fs.ErrPermission", what, err)
		}
	}
	must(t, f.Write(root+"/ro/file", []byte("x"), 0o644))
	must(t, f.Chmod(root+"/ro", 0o755))
	must(t, f.Remove(root+"/ro/file"))
	if err := f.Chmod(root+"/none", 0o755); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Chmod of nothing gave %v; want fs.ErrNotExist", err)
	}
}

func TestTheMachinesFilesKeepTheContract(t *testing.T) { contract(t, Files{}, t.TempDir()) }

func TestTheFakesFilesKeepTheContract(t *testing.T) { contract(t, fake.NewFiles(), "/r") }

func TestTheMachinesStampSaysWhenTheFileChanged(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().Add(-time.Second)
	must(t, Files{}.Write(dir+"/s", nil, 0o644))
	if s, err := (Files{}).Stamp(dir + "/s"); err != nil || s.Changed.Before(before) || s.Changed.After(time.Now()) {
		t.Errorf("Stamp = %v, %v; want it changed just now", s, err)
	}
}
