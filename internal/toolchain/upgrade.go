package toolchain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/sources"
)

// Named gives the pin a command names: by its key, as aqua:rhysd/actionlint, or by the name of a program it puts on
// the PATH, as actionlint. A program's name that two pins could mean is refused, with each of them.
func Named(r Repo, tool string) (sources.Pin, error) {
	if !strings.Contains(tool, ":") {
		return Why(r, tool)
	}
	pin, err := sources.ParsePin(tool)
	if err != nil {
		return sources.Pin{}, err
	}
	if pin.Version != "" {
		return sources.Pin{}, fmt.Errorf("%s names a version: name the pin without it, as %s", tool, pin.Key())
	}
	for _, p := range r.Pins {
		if p.Key() == pin.Key() {
			return p, nil
		}
	}
	return sources.Pin{}, fmt.Errorf("kit.yml pins no %s: kit tools lists the pins", pin.Key())
}

// Why gives the pin that puts a program on the PATH, by the lock: the pin whose file holds the program, on any
// platform.
func Why(r Repo, program string) (sources.Pin, error) {
	var holders []sources.Pin
	for _, p := range r.Pins {
		for _, f := range r.Lock.Pins[p.Key()].Files {
			if _, ok := f.Programs[program]; ok {
				holders = append(holders, p)
				break
			}
		}
	}
	slices.SortFunc(holders, func(a, b sources.Pin) int { return strings.Compare(a.Key(), b.Key()) })
	switch len(holders) {
	case 0:
		return sources.Pin{}, fmt.Errorf("no pin puts %s on the PATH: kit tools lists the pins", program)
	case 1:
		return holders[0], nil
	}
	var keys []string
	for _, p := range holders {
		keys = append(keys, p.Key())
	}
	return sources.Pin{}, fmt.Errorf("%s could mean %s: name the pin, as %s", program, strings.Join(keys, " or "), keys[0])
}

// named gives the pins a command acts on: each one, where it names none, or the one it names, and what the plan
// says first of a program's name that is not its pin's.
func named(r Repo, tool string) ([]sources.Pin, []string, error) {
	if tool == "" {
		return r.Pins, nil, nil
	}
	pin, err := Named(r, tool)
	if err != nil {
		return nil, nil, err
	}
	var said []string
	if !strings.Contains(tool, ":") && path.Base(pin.ID) != tool {
		said = append(said, tool+" is a program of "+pin.Key())
	}
	return []sources.Pin{pin}, said, nil
}

// Remove plans to take a pin out of kit.yml, and its entry out of kit.lock. Where mise is in use, it refuses, as Add
// does.
func Remove(ctx context.Context, d Desk, r Repo, tool string) (plan.Plan, error) {
	if err := alone(d, r, "take it out of mise's own file"); err != nil {
		return plan.Plan{}, err
	}
	pins, said, err := named(r, tool)
	if err != nil {
		return plan.Plan{}, err
	}
	pin := pins[0]
	yml, err := Unpin(r.KitYML, pin)
	if err != nil {
		return plan.Plan{}, err
	}
	lock := Lock{Version: lockVersion, Pins: maps.Clone(r.Lock.Pins)}
	delete(lock.Pins, pin.Key())
	ops, err := r.writes(d, yml, []string{"unpins " + pin.String()}, said, lock)
	return plan.Plan{Act: "tools remove " + pin.Key(), Operations: ops}, err
}

// Upgrade plans to move each pin, as kit.yml reads it, or the one named, to the newest version it allows, and to lock it there. With bump,
// it moves the pin itself to the newest release, as precise as it was: 1.7 becomes 1.8. An exact pin allows one
// version, so it moves only with bump. Where mise is in use, it refuses, as Add does.
func Upgrade(ctx context.Context, d Desk, r Repo, tool string, bump, unconfirmed bool) (plan.Plan, error) {
	if err := alone(d, r, "mise upgrades them"); err != nil {
		return plan.Plan{}, err
	}
	pins, said, err := named(r, tool)
	if err != nil {
		return plan.Plan{}, err
	}
	var pinned []string
	lock := Lock{Version: lockVersion, Pins: maps.Clone(r.Lock.Pins)}
	yml := r.KitYML
	for _, pin := range pins {
		src := r.Sources[pin.Source]
		spec := sources.Spec{Text: pin.Version}
		version := pin.Version
		if bump || !spec.Exact() {
			versions, err := versionsOf(ctx, src, pin)
			if errors.Is(err, sources.ErrCannotList) && tool == "" {
				// An exact pin of a source that cannot list stays where it is; kit tools outdated says so.
				continue
			}
			if err != nil {
				return plan.Plan{}, err
			}
			if bump {
				newest, _ := sources.Newest(sources.Spec{Text: "latest"}, versions)
				if spec = sources.Bumped(spec, newest); spec.Text != pin.Version {
					pin.Version = spec.Text
					pinned = append(pinned, "pins "+pin.String())
					if yml, err = Repin(yml, pin); err != nil {
						return plan.Plan{}, err
					}
				}
			}
			if version, err = newestOf(pin, spec, versions); err != nil {
				return plan.Plan{}, err
			}
		}
		if was := r.Lock.Pins[pin.Key()]; was.Version == version && was.Pin == pin.String() {
			continue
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
	act := "tools upgrade"
	if bump {
		act += " --bump"
	}
	if tool != "" {
		act += " " + tool
	}
	ops, err := r.writes(d, yml, pinned, said, lock)
	return plan.Plan{Act: act, Operations: ops}, err
}

// Behind is a pin, and where it stands among its source's releases: the version locked, the newest the pin allows,
// and the newest release. Where the source cannot list its versions, the last two are empty.
type Behind struct {
	Pin     string `json:"pin"`
	Locked  string `json:"locked"`
	Allowed string `json:"allowed"`
	Newest  string `json:"newest"`
}

// Row gives a pin's standing as kit tools outdated's table has it: the pin, the version locked, the newest it allows,
// and the newest release, or that its source cannot list its versions.
func (b Behind) Row() [4]string {
	if b.Newest == "" {
		return [4]string{b.Pin, b.Locked, "-", "its source cannot list its versions"}
	}
	return [4]string{b.Pin, b.Locked, b.Allowed, b.Newest}
}

// Said gives a pin's standing in words, and the command that moves it where there is one.
func (b Behind) Said() string {
	key, _, _ := strings.Cut(b.Pin[strings.Index(b.Pin, ":"):], "@")
	key = b.Pin[:strings.Index(b.Pin, ":")] + key
	switch {
	case b.Newest == "":
		return fmt.Sprintf("%s stays at %s: its source cannot list its versions", b.Pin, b.Locked)
	case b.Locked != b.Allowed:
		return fmt.Sprintf("%s is at %s; it allows %s, and %s is out: kit tools upgrade %s moves the lock", b.Pin, b.Locked,
			b.Allowed, b.Newest, key)
	case b.Pin == key+"@"+b.Allowed:
		return fmt.Sprintf("%s is at %s, the one version it allows; %s is out: kit tools upgrade --bump %s moves the pin",
			b.Pin, b.Locked, b.Newest, key)
	}
	return fmt.Sprintf("%s is at %s, the newest it allows; %s is out: kit tools upgrade --bump %s moves the pin", b.Pin,
		b.Locked, b.Newest, key)
}

// Outdated says each pin, or the one named, that is behind: whose locked version is not the newest it allows, or
// that allows no newer release than the newest there is. It changes nothing.
func Outdated(ctx context.Context, d Desk, r Repo, tool string) ([]Behind, error) {
	pins, _, err := named(r, tool)
	if err != nil {
		return nil, err
	}
	var behind []Behind
	for _, pin := range pins {
		b := Behind{Pin: pin.String(), Locked: r.Lock.Pins[pin.Key()].Version}
		versions, err := r.Sources[pin.Source].Versions(ctx, pin.ID)
		switch {
		case errors.Is(err, sources.ErrCannotList):
			behind = append(behind, b)
			continue
		case err != nil:
			return nil, err
		}
		spec := sources.Spec{Text: pin.Version}
		b.Allowed, _ = sources.Newest(spec, versions)
		if spec.Exact() {
			b.Allowed = pin.Version
		}
		b.Newest, _ = sources.Newest(sources.Spec{Text: "latest"}, versions)
		if b.Locked != b.Allowed || b.Allowed != b.Newest {
			behind = append(behind, b)
		}
	}
	return behind, nil
}
