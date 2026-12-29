// Package toolchain holds the tools a repository pins: the lock in kit.lock, the check that holds kit.yml's pins and
// the lock to each other, the cache, and the acts that pin, lock, fetch, and run them. Where a tool comes from is the
// sources package's. It reads and writes only through ports. It may import model, data, ports, plan, and sources.
package toolchain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/sources"
)

// lockVersion is the version of kit.lock that kit writes: the second, keyed by pin. The first was keyed by tools'
// names, before each pin named its source.
const lockVersion = 2

// Lock is kit.lock: each tool kit.yml pins, by its pin's key, locked for every platform.
type Lock struct {
	Version int               `json:"version"`
	Pins    map[string]Locked `json:"pins"`
}

// Locked is one tool, locked: the pin as kit.yml wrote it, the version kit locked, what its source held of it then,
// the entry it was made from, and its file for each platform.
type Locked struct {
	Pin     string                          `json:"pin"`
	Version string                          `json:"version"`
	Source  sources.Read                    `json:"source"`
	Entry   sources.Entry                   `json:"entry"`
	Files   map[sources.Platform]LockedFile `json:"files"`
}

// LockedFile is the file of one platform: where it is downloaded from, its sha256, the digest of the tree it holds,
// as TreeDigest takes it, each program in it, by its name, and what confirmed the file's digest beside kit's own download: "github", "published", or nothing, where it was
// pinned with --unconfirmed.
type LockedFile struct {
	URL       string                   `json:"url"`
	Digest    string                   `json:"digest"`
	Tree      string                   `json:"tree,omitempty"`
	Programs  map[string]LockedProgram `json:"programs"`
	Confirmed []string                 `json:"confirmed"`
}

// LockedProgram is one program in a file: its path there, and its own sha256.
type LockedProgram struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// Finding is one thing a check finds wrong: where, what, why it breaks "the same tools", and the fix.
type Finding struct {
	Where string `json:"where"`
	What  string `json:"what"`
	Why   string `json:"why"`
	Fix   string `json:"fix"`
}

// ReadLock reads kit.lock. A lock that is absent locks nothing. A lock of the first version locks nothing kit can
// run, and says so as its Version.
func ReadLock(text []byte) (Lock, error) {
	lock := Lock{Version: lockVersion, Pins: map[string]Locked{}}
	if len(text) == 0 {
		return lock, nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(text, &top) == nil && top["tools"] != nil && top["version"] == nil {
		lock.Version = 1
		return lock, nil
	}
	var checked any
	if err := data.Decode(data.Source{Name: "kit.lock", Text: text}, "lock", &checked); err != nil {
		var at *data.Error
		if errors.As(err, &at) {
			at.Message += ": kit tools lock makes it again"
		}
		return lock, err
	}
	err := json.Unmarshal(text, &lock)
	return lock, err
}

// JSON gives kit.lock's text: sorted, indented, and with a final newline, so the same lock is the same bytes.
func (l Lock) JSON() []byte {
	text, _ := json.MarshalIndent(l, "", "  ")
	return append(text, '\n')
}

// CheckLock holds kit.yml's pins and kit.lock to each other: every pin is locked, as kit.yml pins it, from what its
// source holds now, with a file and every digest for every platform, each file and program the one its entry names,
// and the lock holds nothing else. What a source cannot say of a tool is an error; a tool it does not hold is a
// finding.
func CheckLock(ctx context.Context, open map[string]sources.Source, pins []sources.Pin, lock Lock) ([]Finding, error) {
	var found []Finding
	relock := func(what, why string) {
		found = append(found, Finding{"kit.lock", what, why, "kit tools lock"})
	}
	if lock.Version == 1 {
		relock("kit.lock is of its first shape, keyed by tools' names", "kit reads a lock keyed by pins, each of which names its source")
		return found, nil
	}
	pinned := map[string]bool{}
	for _, pin := range pins {
		pinned[pin.Key()] = true
		src := open[pin.Source]
		read, err := src.Read(ctx, pin.ID)
		var none *sources.NoEntry
		if errors.As(err, &none) {
			found = append(found, Finding{"kit.yml", err.Error(), "kit cannot say where its releases are, so it cannot fetch it",
				"pin it from a source that holds it, or give its entry in a source of the kind github"})
			continue
		}
		if err != nil {
			return nil, err
		}
		l, ok := lock.Pins[pin.Key()]
		if !ok {
			relock("kit.lock holds no "+pin.Key(), "kit.yml pins it, and no digest says which bytes to run")
			continue
		}
		switch {
		case l.Pin != pin.String():
			relock(fmt.Sprintf("kit.lock holds %s, and kit.yml pins %s", l.Pin, pin), "a desk and CI would not agree on the version to run")
			continue
		case !allows(pin, l.Version):
			relock(fmt.Sprintf("kit.lock holds %s at %s, and kit.yml pins %s", l.Pin, l.Version, pin),
				"the lock would fetch a version that the pin does not allow")
			continue
		}
		entry, err := src.Entry(ctx, pin.ID, l.Version)
		if err != nil {
			return nil, err
		}
		if l.Source != read || !reflect.DeepEqual(l.Entry, entry) {
			relock(fmt.Sprintf("kit.lock was made from what the source %s held of %s then, and it holds another entry now",
				pin.Source, pin.ID), "the files the lock names are not those the entry now names")
			continue
		}
		found = append(found, checkFiles(pin.Key(), entry, l)...)
	}
	for _, key := range slices.Sorted(maps.Keys(lock.Pins)) {
		if !pinned[key] {
			relock("kit.lock holds "+key+", which kit.yml does not pin", "the lock says more than the pins do")
		}
	}
	for _, clash := range clashes(lock) {
		found = append(found, Finding{"kit.yml", clash, "kit links each program in .kit/bin by its name, so one name is one pin's",
			"pin one of them"})
	}
	return found, nil
}

// allows says whether a pin, as kit.yml reads it, allows a version: an exact pin its own alone, and a loose one any
// version it names, though never a pre-release.
func allows(pin sources.Pin, version string) bool {
	_, ok := sources.Newest(sources.Spec{Text: pin.Version}, []string{version})
	return ok
}

// clashes says each program's name that more than one pin of a lock holds, on any platform, and each two names that
// differ in case alone, which a file system that does not tell case apart, as macOS's, takes for one.
func clashes(lock Lock) []string {
	type held struct{ name, key string }
	holders := map[string][]held{}
	for _, key := range slices.Sorted(maps.Keys(lock.Pins)) {
		names := map[string]bool{}
		for _, f := range lock.Pins[key].Files {
			for name := range f.Programs {
				names[name] = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(names)) {
			folded := strings.ToLower(name)
			holders[folded] = append(holders[folded], held{name, key})
		}
	}
	var said []string
	for _, folded := range slices.Sorted(maps.Keys(holders)) {
		each := holders[folded]
		if len(each) < 2 {
			continue
		}
		slices.SortFunc(each, func(a, b held) int { return strings.Compare(a.name+" "+a.key, b.name+" "+b.key) })
		var keys, spelt []string
		for _, h := range each {
			keys, spelt = append(keys, h.key), append(spelt, h.name+", of "+h.key+",")
		}
		if slices.IndexFunc(each, func(h held) bool { return h.name != each[0].name }) < 0 {
			said = append(said, fmt.Sprintf("the program %s is both %s's", each[0].name, strings.Join(keys, "'s and ")))
		} else {
			said = append(said, fmt.Sprintf("the programs %s are one name where case is not told apart",
				strings.Join(spelt, " and ")))
		}
	}
	return said
}

// oneEach refuses a lock in which two pins hold a program of one name: kit links each program in .kit/bin by its
// name, so the one it ran would be whichever it took first.
func oneEach(lock Lock) error {
	if said := clashes(lock); len(said) > 0 {
		return fmt.Errorf("%s: kit links each program in .kit/bin by its name, so one name is one pin's", said[0])
	}
	return nil
}

// checkFiles holds each platform's file of a lock to its entry: the file the entry names, by its address, and each
// program it names, at its path, with its digest, and no other.
func checkFiles(key string, entry sources.Entry, l Locked) []Finding {
	var found []Finding
	relock := func(why, format string, a ...any) {
		found = append(found, Finding{"kit.lock", fmt.Sprintf(format, a...), why, "kit tools lock"})
	}
	for _, p := range sources.Platforms {
		f, ok := l.Files[p]
		want := entry.Files[p]
		if !ok || f.URL == "" || f.Digest == "" {
			relock("a machine of that platform has nothing to fetch", "kit.lock holds no file of %s for %s", key, p)
			continue
		}
		if f.URL != want.URL {
			relock("the lock would fetch what no pin names; its digest holds the bytes, and not where they come from",
				"kit.lock fetches %s for %s from %s, which is not the file its entry names", key, p, f.URL)
			continue
		}
		if f.Tree == "" {
			relock("kit fetches no tool whose tree it cannot check", "kit.lock holds no digest of %s's tree for %s", key, p)
		}
		for _, name := range slices.Sorted(maps.Keys(want.Programs)) {
			got := f.Programs[name]
			switch {
			case got.Path != want.Programs[name]:
				relock("the lock would run what no pin names", "kit.lock runs %s's program %s for %s from %s in its file, "+
					"and its entry names %s", key, name, p, got.Path, want.Programs[name])
			case got.Digest == "":
				relock("kit cannot check the program before it runs it", "kit.lock holds no digest of %s's program %s for %s",
					key, name, p)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(f.Programs)) {
			if _, ok := want.Programs[name]; !ok {
				relock("the lock would run what no pin names", "kit.lock runs %s's program %s for %s, which its entry does not name",
					key, name, p)
			}
		}
	}
	return found
}
