package toolchain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/empowerite/kit/internal/ports"
)

// Manager is a tool manager kit found in a repository: its name, and the file that shows it is in use.
type Manager struct {
	Name, File string
}

// Where mise's files stand, and their names there: at the root and in .config/, mise.toml and its forms, such as
// .mise.toml, mise.local.toml, and mise.ci.toml for MISE_ENV=ci, with the lock beside each; in mise/, .mise/, and
// .config/mise/, config.toml and mise.toml and their forms; in their conf.d/, each .toml, and a folder's mise.toml.
// Names are matched in any case, since a file system that ignores case gives MISE.toml to mise as mise.toml. A
// .miserc.toml, and its forms, can name other files for mise to read, so kit reads no clone that holds one.
var (
	miseNamed  = regexp.MustCompile(`(?i)^\.?mise(\.[^.]+)*\.(toml|lock)$`)
	miseInDir  = regexp.MustCompile(`(?i)^(config|mise)(\.[^.]+)*\.(toml|lock)$`)
	miseConfD  = regexp.MustCompile(`(?i)\.toml$`)
	miseFolder = regexp.MustCompile(`(?i)^mise(\.[^.]+)*\.toml$`)
	miseRC     = regexp.MustCompile(`(?i)^\.?miserc(\.[^.]+)*\.toml$`)
	miseDirs   = []struct {
		dir   string
		names *regexp.Regexp
	}{
		{"", miseNamed}, {".config", miseNamed}, {"mise", miseInDir}, {".mise", miseInDir}, {".config/mise", miseInDir},
		{"mise/conf.d", miseConfD}, {".mise/conf.d", miseConfD}, {".config/mise/conf.d", miseConfD},
	}
)

// listed gives the names a folder of the repository holds, or none where there is no such folder.
func listed(files ports.Files, dir string) ([]string, error) {
	names, err := files.List(dir)
	if err == nil {
		return names, nil
	}
	if info, stat := files.Stat(dir); errors.Is(stat, fs.ErrNotExist) || (stat == nil && !info.IsDir()) {
		return nil, nil
	}
	return nil, err
}

// miseFilesIn gives every file of mise's a repository holds, by its path from the root, in the order mise's folders
// are read: its files of configuration, by any MISE_ENV, local or not, the locks beside them, and .tool-versions,
// which mise reads too.
func miseFilesIn(files ports.Files, root string) ([]string, error) {
	var found []string
	for _, at := range miseDirs {
		names, err := listed(files, path.Join(root, at.dir))
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			rel := path.Join(at.dir, name)
			if miseRC.MatchString(name) {
				return nil, fmt.Errorf("kit does not read a clone that holds %q, which can name other files for mise to "+
					"read, so kit cannot tell which tools mise runs", rel)
			}
			if at.names.MatchString(name) {
				if err := plain(rel); err != nil {
					return nil, err
				}
				found = append(found, rel)
				continue
			}
			if at.names != miseConfD {
				continue
			}
			inner, err := listed(files, path.Join(root, rel))
			if err != nil {
				return nil, err
			}
			for _, name := range inner {
				if !miseFolder.MatchString(name) {
					continue
				}
				if err := plain(rel + "/" + name); err != nil {
					return nil, err
				}
				found = append(found, rel+"/"+name)
			}
		}
	}
	text, err := read(files, root+"/.tool-versions")
	if text != nil {
		found = append(found, ".tool-versions")
	}
	return found, err
}

// plain refuses a name with a character that is not printed, such as a line's end, which could pass for other words
// where kit shows it. kit reads no such name, so a clone cannot hide a file of mise's behind one.
func plain(name string) error {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("kit does not read a clone that holds %q: its name holds a character that is not printed", name)
	}
	return nil
}

// miseConfigs gives mise's files of configuration among its files: those that are not a lock, nor .tool-versions.
func miseConfigs(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return !strings.HasSuffix(strings.ToLower(name), ".toml")
	})
}

// words gives the words of a file of mise's name between its first and its last: "local" and its MISE_ENV, as
// mise.ci.local.toml holds them.
func words(name string) []string {
	parts := strings.Split(strings.ToLower(strings.TrimPrefix(path.Base(name), ".")), ".")
	return parts[1 : len(parts)-1]
}

// local says whether a file of mise's is local to a desk, as mise.local.toml is: the person's own, and not checked in.
func local(name string) bool { return slices.Contains(words(name), "local") }

// envOf says whether a file of mise's is read for a MISE_ENV alone, as mise.ci.toml is. A file in a conf.d is read
// whatever the MISE_ENV.
func envOf(name string) bool {
	return !strings.Contains(name, "conf.d/") && len(slices.DeleteFunc(words(name), func(w string) bool { return w == "local" })) > 0
}

// miseLockOf gives the lock mise keeps beside a file of configuration: in its folder, or for one in a conf.d, the
// folder above it, named mise.lock, with the file's MISE_ENV and local in the name, as mise.ci.lock and
// mise.local.lock are.
func miseLockOf(config string) string {
	dir := path.Dir(config)
	switch {
	case path.Base(dir) == "conf.d":
		return path.Join(path.Dir(dir), "mise.lock")
	case path.Base(path.Dir(dir)) == "conf.d":
		return path.Join(path.Dir(path.Dir(dir)), "mise.lock")
	}
	parts := strings.Split(strings.TrimPrefix(path.Base(config), "."), ".")
	return path.Join(dir, strings.Join(append([]string{"mise"}, parts[1:len(parts)-1]...), ".")+".lock")
}

// managers are the tool managers kit knows by their files, other than mise, whose files miseFilesIn finds. kit reads
// mise's; it names the others, and says that it does not read them yet.
var managers = []struct {
	name  string
	files []string
}{
	{"asdf", []string{".tool-versions"}},
	{"aqua", []string{"aqua.yaml", ".aqua.yaml", "aqua.yml"}},
	{"Nix", []string{"flake.nix"}},
	{"devbox", []string{"devbox.json"}},
	{"Homebrew", []string{"Brewfile"}},
}

// Detect gives the tool managers a repository shows it uses, mise first, then in the order kit knows them. mise is
// in use where any file of its configuration is there, and is named by the first that is checked in.
func Detect(files ports.Files, root string) ([]Manager, error) {
	names, err := miseFilesIn(files, root)
	if err != nil {
		return nil, err
	}
	var found []Manager
	if configs := miseConfigs(names); len(configs) > 0 {
		shared := slices.DeleteFunc(slices.Clone(configs), local)
		found = append(found, Manager{"mise", append(shared, configs...)[0]})
	}
	for _, m := range managers {
		for _, name := range m.files {
			text, err := read(files, root+"/"+name)
			if err != nil {
				return nil, err
			}
			if text != nil {
				found = append(found, Manager{m.name, name})
				break
			}
		}
	}
	return found, nil
}

// misePlatforms are the four platforms as mise.lock names them.
var misePlatforms = []string{"linux-arm64", "linux-x64", "macos-arm64", "macos-x64"}

// relock is the fix of a lock that lacks a platform or a digest.
const relockMise = "mise lock --platform=linux-arm64,linux-x64,macos-arm64,macos-x64"

// miseTools gives the tools a file of mise's configuration pins, with each version as the file writes it.
func miseTools(file string, text []byte) (map[string]string, error) {
	var config struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(text), &config); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	tools := map[string]string{}
	for name, v := range config.Tools {
		switch v := v.(type) {
		case string:
			tools[name] = v
		case []any:
			var each []string
			for _, one := range v {
				each = append(each, fmt.Sprint(one))
			}
			tools[name] = strings.Join(each, ", ")
		case map[string]any:
			tools[name] = fmt.Sprint(v["version"])
		default:
			tools[name] = fmt.Sprint(v)
		}
	}
	return tools, nil
}

// strictMode says whether a file of mise's configuration sets mise's locked mode, under [tool_config] for its folder, or
// under [settings], so that mise refuses a tool its lock does not name.
func strictMode(text []byte) bool {
	var config struct {
		ToolConfig struct {
			Locked bool `toml:"locked"`
		} `toml:"tool_config"`
		Settings struct {
			Locked bool `toml:"locked"`
		} `toml:"settings"`
	}
	toml.Decode(string(text), &config)
	return config.ToolConfig.Locked || config.Settings.Locked
}

// CheckMise holds a file of mise's configuration and the lock beside it to the charter's bar: a lock that is checked
// in, with each version of each tool locked for each of the four platforms, by a digest. Each finding says what, why,
// and the fix. kit changes no file of mise's.
func CheckMise(file string, text []byte, lock string, lockText []byte, tracked bool) ([]Finding, error) {
	tools, err := miseTools(file, text)
	if err != nil {
		return nil, err
	}
	if lockText == nil {
		return []Finding{{file, "mise keeps no lock",
			"without a lock, mise chooses a version when it installs, so a desk and CI can run different tools",
			"set lockfile = true under [settings] in " + file + ", run " + relockMise + ", and commit " + lock}}, nil
	}
	var entries struct {
		Tools map[string][]map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(lockText), &entries); err != nil {
		return nil, fmt.Errorf("%s: %w", lock, err)
	}
	var found []Finding
	add := func(what, why, fix string) { found = append(found, Finding{lock, what, why, fix}) }
	if !tracked {
		add(lock+" is not checked in", "CI does not see a lock that only a desk holds", "git add "+lock+", and commit it")
	}
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		each := entries.Tools[name]
		if len(each) == 0 {
			add(lock+" holds no "+name, file+" pins it, and no digest says which bytes to run", "mise lock")
			continue
		}
		for _, entry := range each {
			tool := name
			if len(each) > 1 {
				tool = fmt.Sprintf("%s %v", name, entry["version"])
			}
			platforms := map[string]map[string]any{}
			for key, v := range entry {
				if p, ok := strings.CutPrefix(key, "platforms."); ok {
					platforms[p], _ = v.(map[string]any)
				}
			}
			if len(platforms) == 0 {
				why, fix := byVersion(name)
				add(fmt.Sprintf("%s %v has a version and no digest", name, entry["version"]), why, fix)
				continue
			}
			for _, p := range misePlatforms {
				locked, ok := platforms[p]
				switch {
				case !ok:
					add(fmt.Sprintf("%s holds no file of %s for %s", lock, tool, p), "a machine of that platform has nothing locked", relockMise)
				case locked["checksum"] == nil || locked["checksum"] == "":
					add(fmt.Sprintf("%s holds no digest of %s for %s", lock, tool, p), "nothing holds what that platform fetches to its bytes", relockMise)
				}
			}
		}
	}
	return found, nil
}

// byVersion says why a tool mise locks by its version alone breaks "the same tools", and the fix, by its backend.
func byVersion(name string) (string, string) {
	switch {
	case strings.HasPrefix(name, "npm:"):
		return "mise installs it from npm by version, and npm chooses its dependencies when it installs, so a desk " +
				"and CI can run different code",
			"pin it in package.json, with package-lock.json checked in, and run it with npx"
	case strings.HasPrefix(name, "pipx:"):
		return "mise installs it with pipx by version, and pip chooses its dependencies when it installs, so a desk " +
				"and CI can run different code",
			"pin it in the repository's own Python lock, such as uv.lock, with its hashes"
	}
	return "mise installs it by version alone, and nothing holds the bytes it fetches to a digest",
		"pin it through a source that keeps a digest, such as mise's aqua: or github: backend, where the tool publishes programs"
}

// checkMise holds each of mise's files of configuration that is checked in to the lock beside it, and finds where
// none sets mise's locked mode for every MISE_ENV: a file read for one MISE_ENV alone sets it for that one alone. A
// desk's local files are the person's own, so they are not held.
func checkMise(ctx context.Context, d Desk, r Repo) ([]Finding, error) {
	names, err := miseFilesIn(d.Files, r.Root)
	if err != nil {
		return nil, err
	}
	var found []Finding
	var shared []string
	strict := false
	for _, config := range slices.DeleteFunc(miseConfigs(names), local) {
		shared = append(shared, config)
		text, err := read(d.Files, r.Root+"/"+config)
		lock := miseLockOf(config)
		var lockText []byte
		if err == nil {
			lockText, err = read(d.Files, r.Root+"/"+lock)
		}
		tracked := false
		if err == nil && lockText != nil {
			tracked, err = d.Git.Tracked(ctx, r.Root, lock)
		}
		var more []Finding
		if err == nil {
			more, err = CheckMise(config, text, lock, lockText, tracked)
		}
		if err != nil {
			return nil, err
		}
		strict = strict || (!envOf(config) && strictMode(text))
		for _, f := range more {
			if !slices.Contains(found, f) {
				found = append(found, f)
			}
		}
	}
	if len(shared) > 0 && !strict {
		found = append(found, Finding{shared[0], "mise does not refuse a tool its lock does not name",
			"without its locked mode, mise looks such a tool up through GitHub's API or a registry, so CI can run " +
				"what no lock holds", "set locked = true under [tool_config] in " + shared[0]})
	}
	return found, nil
}

// CheckAll holds a repository's tools to the charter's bar, with the tool manager it uses: mise's files, or kit's own
// pins and lock where kit is the tool manager. Where there is nothing to work from, it says so, and offers the two
// fixes. A tool manager kit does not read is a finding, since kit cannot check it; where kit is the tool manager, it
// is noted instead, and fails nothing, as the repository may use it for what kit does not pin.
func CheckAll(ctx context.Context, d Desk, r Repo) (found, noted []Finding, err error) {
	ms, err := Detect(d.Files, r.Root)
	if err != nil {
		return nil, nil, err
	}
	mise := slices.ContainsFunc(ms, func(m Manager) bool { return m.Name == "mise" })
	kit := !mise && r.KitYML != ""
	for _, m := range ms {
		if m.Name == "mise" {
			more, err := checkMise(ctx, d, r)
			if err != nil {
				return nil, nil, err
			}
			found = append(found, more...)
			continue
		}
		unread := Finding{m.File, fmt.Sprintf("%s is in use (%s), and kit does not read it yet", m.Name, m.File),
			"kit cannot check that a desk and CI run the same tools", "none from kit yet: kit reads mise alone for now"}
		if kit {
			unread.Why = "kit cannot see whether it pins a tool that kit.yml pins too"
			unread.Fix = "pin each tool in one of them alone"
			noted = append(noted, unread)
			continue
		}
		found = append(found, unread)
	}
	switch {
	case mise && len(r.Pins) > 0:
		found = append(found, Finding{"kit.yml", "kit.yml pins tools, and mise is in use",
			"two tool managers can pin one tool two ways, and a desk and CI may take different ones",
			"pin them in mise's own files, and take tools: out of kit.yml"})
	case kit:
		more, err := CheckLock(ctx, r.Sources, r.Pins, r.Lock)
		if err != nil {
			return nil, nil, err
		}
		found = append(found, more...)
	case len(ms) == 0:
		found = append(found, Finding{".", "kit has nothing to work from: no kit.yml, and no tool manager",
			"nothing pins the tools this repository's work runs with",
			"adopt kit: name a source in kit.yml, as sources: {kit: {kind: kit}}, and kit tools add kit:shellcheck pins a " +
				"tool of it in kit.yml and kit.lock; or, with a tool manager in place, set up its lock"})
	}
	return found, noted, nil
}

// throughMise runs a command through the mise on the machine, once kit may, saying first what the check finds.
func throughMise(ctx context.Context, d Desk, r Repo, argv []string, said io.Writer) error {
	if err := Allowed(ctx, d, r); err != nil {
		return err
	}
	found, _, err := CheckAll(ctx, d, r)
	if err != nil {
		return err
	}
	for _, f := range found {
		fmt.Fprintf(said, "kit: %s: %s\n", f.Where, f.What)
	}
	if len(found) > 0 {
		fmt.Fprintln(said, "kit: kit tools check says each in full, with its fix")
	}
	if err := d.Processes.Replace(ports.Cmd{Path: "mise", Args: append([]string{"exec", "--"}, argv...), Env: d.Machine.Environ()}); err != nil {
		return fmt.Errorf("mise is not installed here, and kit does not install it (%v). mise's own page says how to "+
			"install it: https://mise.jdx.dev/getting-started.html", err)
	}
	return nil
}
