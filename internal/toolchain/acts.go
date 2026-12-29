package toolchain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/ports"
	"github.com/empowerite/kit/internal/sources"
)

// Desk is the machine kit runs on: where it runs, and the systems it reads and changes there.
type Desk struct {
	Dir       string
	Files     ports.Files
	Git       ports.Git
	Releases  ports.Releases
	Downloads ports.Downloads
	Presence  ports.Presence
	Machine   ports.Machine
	Processes ports.Processes
	Clock     ports.Clock
	// Once trusts the checkout for this run alone, and records nothing: the person passed --trust=checkout, as a
	// script of the repository's does. No environment variable sets it.
	Once bool
}

// sources gives what the desk's sources read through.
func (d Desk) sources() sources.Desk {
	return sources.Desk{Releases: d.Releases, Downloads: d.Downloads, Processes: d.Processes, Files: d.Files}
}

// Repo is a repository as kit reads it: its root, the clone's common directory, its kit.yml, with the sources it
// names, opened, and the tools it pins, and its kit.lock.
type Repo struct {
	Root, Common string
	Below        string // the folder the desk is in, by its path from the root, or "" at the root
	KitYML       string // its text, or "" where there is none
	// Rewritten is kit.yml's text in the shape it takes now, where kit.yml is of its first shape, and "" otherwise.
	// The sources and the pins are read from it.
	Rewritten string
	KitLock   []byte // its text, or nil where there is none
	Configs   []sources.Config
	Pins      []sources.Pin
	Sources   map[string]sources.Source
	Lock      Lock
}

// read gives a file's bytes, or nil where there is no such file.
func read(files ports.Files, path string) ([]byte, error) {
	text, err := files.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return text, err
}

// Open finds the repository that holds the desk's directory, and reads its sources, its pins, and its lock. Where
// kit.yml is of its first shape, it reads them from kit.yml as kit tools lock writes it anew, and gives the
// *sources.FirstShape that says so beside the repository.
func Open(ctx context.Context, d Desk) (Repo, error) {
	root, below, common, err := d.Git.Root(ctx, d.Dir)
	if err != nil {
		return Repo{}, err
	}
	r, err := openAt(d, root)
	r.Common, r.Below = common, below
	return r, err
}

// openAt reads the sources, the pins, and the lock of the repository whose root is given. Its common directory is
// not read.
func openAt(d Desk, root string) (Repo, error) {
	r := Repo{Root: root}
	yml, err := read(d.Files, r.Root+"/kit.yml")
	if err != nil {
		return r, err
	}
	r.KitYML = string(yml)
	var shape error
	r.Configs, r.Pins, err = sources.ReadConfigs(data.Source{Name: "kit.yml", Text: yml})
	if first := (*sources.FirstShape)(nil); errors.As(err, &first) {
		shape, r.Rewritten = err, first.Text
		r.Configs, r.Pins, err = sources.ReadConfigs(data.Source{Name: "kit.yml, as kit tools lock would write it", Text: []byte(first.Text)})
		if err != nil {
			return r, fmt.Errorf("%v\n\nand cannot read back what it would write: %v", shape, err)
		}
	}
	if err != nil {
		return r, err
	}
	r.Sources, err = sources.Open(r.Configs, d.sources())
	if err == nil {
		r.KitLock, err = read(d.Files, r.Root+"/kit.lock")
	}
	if err != nil {
		return r, err
	}
	if r.Lock, err = ReadLock(r.KitLock); err != nil {
		return r, err
	}
	return r, shape
}

// region is kit's line in an .envrc: it has direnv put the pinned tools on the PATH. Its markers let kit find it,
// and take it out again.
const region = "# kit:begin - kit's line: it puts the pinned tools on the PATH; kit put it here, and can take it out\n" +
	"eval \"$(kit env --shell=direnv)\"\n" +
	"# kit:end\n"

// writes gives the steps that write kit.yml, kit.lock, and kit's line in an .envrc that exists, each only where it
// changes, and each saying what it changes.
func (r Repo) writes(d Desk, yml string, pinned, first []string, lock Lock) ([]plan.Operation, error) {
	var ops []plan.Operation
	if yml != r.KitYML {
		ops = append(ops, plan.WriteFile(d.Files, r.Root, "kit.yml", []byte(yml), append(slices.Clone(first), pinned...)...))
		first = nil
	}
	if text := lock.JSON(); !bytes.Equal(text, r.KitLock) {
		detail := first
		for _, key := range slices.Sorted(maps.Keys(lock.Pins)) {
			if l := lock.Pins[key]; !reflect.DeepEqual(l, r.Lock.Pins[key]) {
				detail = append(detail, said(l, r.Lock.Pins[key].Version)...)
			}
		}
		ops = append(ops, plan.WriteFile(d.Files, r.Root, "kit.lock", text, detail...))
	}
	envrc, err := read(d.Files, r.Root+"/.envrc")
	if err != nil {
		return nil, err
	}
	if envrc != nil && !strings.Contains(string(envrc), "# kit:begin") {
		text := string(envrc)
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		ops = append(ops, plan.WriteFile(d.Files, r.Root, ".envrc", []byte(text+region),
			"adds kit's line, eval \"$(kit env --shell=direnv)\", between # kit:begin and # kit:end"))
	}
	return ops, nil
}

// said says a locked tool as a plan shows it: the version it is locked at, where the pin is loose, and the one it
// was locked at before, where that was another; then each platform's file, its digest, and what confirmed it.
func said(l Locked, was string) []string {
	head := l.Pin
	if !strings.HasSuffix(l.Pin, "@"+l.Version) {
		head += " at " + l.Version
	}
	if was != "" && was != l.Version {
		head += ", which was " + was
	}
	lines := []string{head + ", for each platform:"}
	for _, p := range sources.Platforms {
		f := l.Files[p]
		by := "confirmed by " + strings.Join(f.Confirmed, " and ")
		if len(f.Confirmed) == 0 {
			by = "confirmed by nothing: pinned with --unconfirmed"
		}
		lines = append(lines, fmt.Sprintf("  %s  %s", p, f.URL), fmt.Sprintf("    %s, %s", f.Digest, by))
	}
	return lines
}

// alone refuses to pin where mise is in use: one tool manager pins a repository's tools, and there it is mise.
func alone(d Desk, r Repo, what string) error {
	ms, err := Detect(d.Files, r.Root)
	if err != nil {
		return err
	}
	if len(ms) > 0 && ms[0].Name == "mise" {
		return fmt.Errorf("mise is in use here (%s), and one tool manager pins a repository's tools: %s", ms[0].File, what)
	}
	return nil
}

// Add plans to pin a tool, given as a pin, and to lock it for every platform. With no version, it is pinned at the
// tool's newest; with a loose one, it is locked at the version locked already, where the pin allows it, or else at the
// newest the pin allows. The plan writes kit.yml and kit.lock, each only where it changes. The pin's source is one
// kit.yml names. Where mise is in use, it refuses, and says to pin the tool in mise's file.
func Add(ctx context.Context, d Desk, r Repo, text string, unconfirmed bool) (plan.Plan, Locked, error) {
	pin, err := sources.ParsePin(text)
	if err != nil {
		return plan.Plan{}, Locked{}, err
	}
	if err := alone(d, r, "pin "+pin.ID+" in mise's own file"); err != nil {
		return plan.Plan{}, Locked{}, err
	}
	src, ok := r.Sources[pin.Source]
	if !ok {
		return plan.Plan{}, Locked{}, fmt.Errorf("%s names the source %s, and kit.yml's sources: names no %s: name it "+
			"there once, with its kind and its settings, as kit: {kind: kit}", text, pin.Source, pin.Source)
	}
	var version string
	if pin.Version == "" {
		version, err = newest(ctx, src, pin, sources.Spec{Text: "latest"})
		pin.Version = version
	} else {
		version, err = chosen(ctx, src, pin, r.Lock.Pins[pin.Key()].Version)
	}
	if err != nil {
		return plan.Plan{}, Locked{}, err
	}
	l, err := resolve(ctx, d, src, pin, version, unconfirmed)
	if err != nil {
		return plan.Plan{}, Locked{}, err
	}
	yml, err := Repin(r.KitYML, pin)
	if err != nil {
		return plan.Plan{}, Locked{}, err
	}
	lock := Lock{Version: lockVersion, Pins: maps.Clone(r.Lock.Pins)}
	lock.Pins[pin.Key()] = l
	if err := oneEach(lock); err != nil {
		return plan.Plan{}, Locked{}, err
	}
	ops, err := r.writes(d, yml, []string{"pins " + pin.String()}, nil, lock)
	return plan.Plan{Act: "tools add " + pin.String(), Operations: ops}, l, err
}

// resolve locks a pin at a version it allows, from what its source holds of it now.
func resolve(ctx context.Context, d Desk, src sources.Source, pin sources.Pin, version string, unconfirmed bool) (Locked, error) {
	read, err := src.Read(ctx, pin.ID)
	if err != nil {
		return Locked{}, err
	}
	e, err := src.Entry(ctx, pin.ID, version)
	if err != nil {
		return Locked{}, err
	}
	at := pin
	at.Version = version
	l, err := Resolve(ctx, d.Releases, d.Downloads, at, read, e, unconfirmed)
	l.Pin = pin.String()
	return l, err
}

// chosen gives the version a pin locks at: an exact pin's own; else the version locked already, where the pin still
// allows it; else the newest the pin allows of what its source lists. So a new release changes nothing until kit
// tools upgrade.
func chosen(ctx context.Context, src sources.Source, pin sources.Pin, locked string) (string, error) {
	spec, err := sources.ParseSpec(pin.Version)
	switch {
	case err != nil:
		return "", fmt.Errorf("%s: %w", pin, err)
	case spec.Exact():
		return pin.Version, nil
	case locked != "" && allows(pin, locked):
		return locked, nil
	}
	return newest(ctx, src, pin, spec)
}

// newest gives the newest version a spec allows of what a pin's source lists.
func newest(ctx context.Context, src sources.Source, pin sources.Pin, spec sources.Spec) (string, error) {
	versions, err := versionsOf(ctx, src, pin)
	if err != nil {
		return "", err
	}
	return newestOf(pin, spec, versions)
}

// newestOf gives the newest of a pin's versions that a spec allows, and says the fix where it allows none.
func newestOf(pin sources.Pin, spec sources.Spec, versions []string) (string, error) {
	version, ok := sources.Newest(spec, versions)
	switch {
	case len(versions) == 0:
		return "", fmt.Errorf("%s:%s@%s allows no release of %s: the source %s lists none: pin a version it holds, as %s:%s@1.2.3",
			pin.Source, pin.ID, spec.Text, pin.ID, pin.Source, pin.Source, pin.ID)
	case !ok:
		return "", fmt.Errorf("%s:%s@%s allows no release of %s: its newest is %s: pin a version it allows, or kit tools "+
			"upgrade --bump %s moves the pin", pin.Source, pin.ID, spec.Text, pin.ID, versions[0], pin.Key())
	}
	return version, nil
}

// versionsOf gives the versions a pin's source lists of it, newest first. A source that cannot list them takes an exact
// version alone, and says so.
func versionsOf(ctx context.Context, src sources.Source, pin sources.Pin) ([]string, error) {
	versions, err := src.Versions(ctx, pin.ID)
	if errors.Is(err, sources.ErrCannotList) {
		return nil, fmt.Errorf("%s:%s takes an exact version alone, as %s:%s@1.2.3: %w", pin.Source, pin.ID, pin.Source, pin.ID, err)
	}
	return versions, err
}

// Relock plans to lock every pin again, for every platform, and to keep nothing else in kit.lock. Each pin keeps the
// version locked already, where it still allows it. Where kit.yml is of
// its first shape, the plan writes it anew too. Where mise is in use, it refuses, as Add does.
func Relock(ctx context.Context, d Desk, r Repo, unconfirmed bool) (plan.Plan, error) {
	if err := alone(d, r, "mise locks them, and kit.lock is not kept beside it"); err != nil {
		return plan.Plan{}, err
	}
	lock := Lock{Version: lockVersion, Pins: map[string]Locked{}}
	for _, pin := range r.Pins {
		src := r.Sources[pin.Source]
		version, err := chosen(ctx, src, pin, r.Lock.Pins[pin.Key()].Version)
		if err != nil {
			return plan.Plan{}, err
		}
		l, err := resolve(ctx, d, src, pin, version, unconfirmed)
		if err != nil {
			return plan.Plan{}, err
		}
		lock.Pins[pin.Key()] = l
	}
	if err := oneEach(lock); err != nil {
		return plan.Plan{}, err
	}
	yml, detail := r.KitYML, []string(nil)
	if r.Rewritten != "" {
		yml, detail = r.Rewritten, []string{"writes each pin with its source, the shape kit.yml takes now"}
	}
	ops, err := r.writes(d, yml, detail, nil, lock)
	return plan.Plan{Act: "tools lock", Operations: ops}, err
}
