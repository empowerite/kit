// Package sources holds where a repository's tools come from: the pins kit.yml writes, the sources it names, and the
// kinds of source kit reads. A source gives a tool's versions, and the entry of one version: its file for each
// platform, and the programs inside it. It reads only through ports. It may import model, data, and ports.
package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/ports"
)

// Platform is a system and a machine, as "darwin/arm64".
type Platform string

// Platforms are the four a lock covers, the four kit builds for.
var Platforms = []Platform{"darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64"}

// Pin is one tool kit.yml pins: the source it comes from, its id there, its version, and how it is installed, where
// a kind of source offers more than kit's own fetch.
type Pin struct{ Source, ID, Version, Install string }

// pinShape is a pin's text: a source's name, an id, and a version. An id that starts with @ is an npm package's, with
// its scope.
var pinShape = regexp.MustCompile(`^([a-z][a-z0-9-]*):(@[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*|` +
	`[A-Za-z0-9][A-Za-z0-9._/-]*)(?:@([0-9A-Za-z][0-9A-Za-z.+_-]*))?$`)

// ParsePin reads a pin, as aqua:rhysd/actionlint@1.7. Its version may be absent, where a caller allows it.
func ParsePin(text string) (Pin, error) {
	if !strings.Contains(text, ":") {
		return Pin{}, fmt.Errorf("%s: a pin names its source, as aqua:rhysd/actionlint@1.7", text)
	}
	m := pinShape.FindStringSubmatch(text)
	if m == nil {
		return Pin{}, fmt.Errorf("%s: a pin is <source>:<id>@<version>, as aqua:rhysd/actionlint@1.7", text)
	}
	return Pin{Source: m[1], ID: m[2], Version: m[3]}, nil
}

// Key is what names a pin's tool apart from its version, as aqua:rhysd/actionlint: kit.lock is keyed by it.
func (p Pin) Key() string { return p.Source + ":" + p.ID }

// String gives the pin as kit.yml writes it.
func (p Pin) String() string {
	if p.Version == "" {
		return p.Key()
	}
	return p.Key() + "@" + p.Version
}

// Config is one source kit.yml names: its name, its kind, and the settings of its kind.
type Config struct {
	Name, Kind string
	Settings   map[string]any
}

// installs are the ways of installing, past kit's own fetch, that each kind of source takes.
var installs = map[string][]string{}

// ReadConfigs gives the sources kit.yml names, sorted by name, and the tools it pins, sorted by key. A kit.yml that
// is absent or holds nothing names nothing. A kit.yml of the first shape, whose tools: maps names to versions, is
// refused with the lines that pin the same tools now.
func ReadConfigs(src data.Source) ([]Config, []Pin, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src.Text, &doc); err == nil {
		if len(doc.Content) == 0 {
			return nil, nil, nil
		}
		if at := keyOf(doc.Content[0], "tools"); at >= 0 && doc.Content[0].Content[at+1].Kind == yaml.MappingNode {
			if keyOf(doc.Content[0], "sources") >= 0 {
				return nil, nil, &data.Error{File: src.Name, Line: doc.Content[0].Content[at].Line, Message: "tools: maps names to " +
					"versions, and sources: is in kit.yml already: write tools: as a list of pins, each naming one of its " +
					"sources, as - kit:shellcheck@0.11.0"}
			}
			return nil, nil, firstShape(src.Name, &doc, at)
		}
	}
	var file struct {
		Sources map[string]map[string]any `yaml:"sources"`
		Tools   []yaml.Node               `yaml:"tools"`
	}
	if err := data.Decode(src, "kit", &file); err != nil {
		return nil, nil, err
	}
	var configs []Config
	kinds := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(file.Sources)) {
		settings := file.Sources[name]
		kind, _ := settings["kind"].(string)
		delete(settings, "kind")
		configs = append(configs, Config{name, kind, settings})
		kinds[name] = kind
	}
	var pins []Pin
	lines := map[string]int{}
	for i, n := range file.Tools {
		at := func(format string, a ...any) error {
			return &data.Error{File: src.Name, Line: n.Line, Message: fmt.Sprintf("tools[%d]: ", i) + fmt.Sprintf(format, a...)}
		}
		text, install := n.Value, ""
		if n.Kind == yaml.MappingNode {
			var item struct{ Pin, Install string }
			n.Decode(&item)
			text, install = item.Pin, item.Install
		}
		pin, err := ParsePin(text)
		kind, named := kinds[pin.Source]
		line, twice := lines[pin.Key()]
		switch {
		case err != nil:
			return nil, nil, at("%v", err)
		case pin.Version == "":
			return nil, nil, at("%s names no version: kit.yml pins <source>:<id>@<version>", text)
		case specErr(pin.Version) != nil:
			return nil, nil, at("%v", specErr(pin.Version))
		case !named:
			return nil, nil, at("%s names the source %s, and sources: names no %s", text, pin.Source, pin.Source)
		case twice:
			return nil, nil, at("%s pins %s, which line %d pins already: a tool is pinned once", text, pin.Key(), line)
		case install != "" && !slices.Contains(installs[kind], install):
			return nil, nil, at("%s takes install: %s, and a source of kind %s installs nothing itself", text, install, kind)
		}
		pin.Install = install
		lines[pin.Key()] = n.Line
		pins = append(pins, pin)
	}
	slices.SortFunc(pins, func(a, b Pin) int { return strings.Compare(a.Key(), b.Key()) })
	return configs, pins, nil
}

// specErr says what is wrong with a pin's version, where it is no version kit takes.
func specErr(version string) error {
	_, err := ParseSpec(version)
	return err
}

// FirstShape is a kit.yml of the shape it had before each pin named its source: tools: maps each tool's name to its
// version, or to an entry of the repository's own. Text is the same kit.yml, written so that each pin names its
// source: kit's list's tools from a source of the kind kit, and the repository's own entries from one of the kind
// github.
type FirstShape struct{ File, Text string }

func (e *FirstShape) Error() string {
	return e.File + ": tools: maps names to versions, the shape kit.yml had before each pin named its source. " +
		"kit tools lock writes it so:\n\n  " + strings.ReplaceAll(strings.TrimSuffix(e.Text, "\n"), "\n", "\n  ")
}

// firstShape gives the error of a kit.yml of the first shape, whose key tools: is at that index of its mapping, with
// its text written anew. Each pin keeps the comments of the tool it was. A source of the kind github holds one entry
// for each repository, so a second tool of one repository takes a source of its own: github-2, and so on.
func firstShape(file string, doc *yaml.Node, at int) error {
	top := doc.Content[0]
	tools := top.Content[at+1]
	list := &yaml.Node{Kind: yaml.SequenceNode}
	kit := false
	var held []*yaml.Node // the entries of each source of the kind github, in order: github, github-2, ...
	for i := 0; i+1 < len(tools.Content); i += 2 {
		key, v := tools.Content[i], tools.Content[i+1]
		pin := func(text string) {
			item := scalar(text)
			item.HeadComment, item.LineComment = key.HeadComment, key.LineComment+v.LineComment
			item.FootComment = key.FootComment + v.FootComment
			list.Content = append(list.Content, item)
		}
		if v.Kind != yaml.MappingNode {
			pin("kit:" + key.Value + "@" + v.Value)
			kit = true
			continue
		}
		var version, repo string
		entry := &yaml.Node{Kind: yaml.MappingNode}
		for j := 0; j+1 < len(v.Content); j += 2 {
			switch key, value := v.Content[j], v.Content[j+1]; key.Value {
			case "version":
				version = value.Value
			case "github":
				repo = value.Value
			default:
				entry.Content = append(entry.Content, key, value)
			}
		}
		n := slices.IndexFunc(held, func(entries *yaml.Node) bool { return keyOf(entries, repo) < 0 })
		if n < 0 {
			n, held = len(held), append(held, &yaml.Node{Kind: yaml.MappingNode})
		}
		held[n].Content = append(held[n].Content, scalar(repo), entry)
		pin(githubSource(n) + ":" + repo + "@" + version)
	}
	sources := &yaml.Node{Kind: yaml.MappingNode}
	if kit {
		sources.Content = append(sources.Content, scalar("kit"), mapping("kind", scalar("kit")))
	}
	for n, entries := range held {
		sources.Content = append(sources.Content, scalar(githubSource(n)), mapping("kind", scalar("github"), "entries", entries))
	}
	key := scalar("sources")
	key.HeadComment, top.Content[at].HeadComment = top.Content[at].HeadComment, ""
	top.Content[at+1] = list
	top.Content = slices.Insert(top.Content, at, key, sources)
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	enc.Encode(doc)
	enc.Close()
	return &FirstShape{file, b.String()}
}

// githubSource names the source of the kind github that a kit.yml of the first shape writes anew takes its nth
// repository's entry to, from 0: github, then github-2, and so on.
func githubSource(n int) string {
	if n == 0 {
		return "github"
	}
	return fmt.Sprintf("github-%d", n+1)
}

// keyOf gives the index of a mapping's key, or -1 where the mapping has no such key or is no mapping. Only keys are
// matched, and never a value that reads the same.
func keyOf(n *yaml.Node, key string) int {
	if n.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// scalar gives a node of one value.
func scalar(value string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: value} }

// mapping gives a node of keys and their values, in the order given.
func mapping(pairs ...any) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(pairs); i += 2 {
		m.Content = append(m.Content, scalar(pairs[i].(string)), pairs[i+1].(*yaml.Node))
	}
	return m
}

// Read is what a source held of a tool when kit read it, as the lock records it: the source's kind, where the kind
// has one, what the source was read at, and the digest of what it held of the tool.
type Read struct {
	Kind   string `json:"kind"`
	At     string `json:"at,omitempty"`
	Digest string `json:"digest"`
}

// Asset is a file of a GitHub release: the repository, the release's tag, and the file's name.
type Asset struct {
	Repo string `json:"repo"`
	Tag  string `json:"tag"`
	Name string `json:"name"`
}

// File is a tool's file for one platform: where it is downloaded from, how it is packed, where the tool publishes its
// checksum, if it does, the GitHub release's file it is, where it is one, whose digest GitHub keeps, and each
// program's path inside it, by the program's name. Rosetta says a file for x86-64 is what macOS on arm64 runs.
type File struct {
	URL       string            `json:"url"`
	Format    string            `json:"format"`
	Checksums string            `json:"checksums,omitempty"`
	Release   *Asset            `json:"release,omitempty"`
	Programs  map[string]string `json:"programs"`
	Rosetta   bool              `json:"rosetta,omitempty"`
}

// Entry is one version of a tool, as its source gives it: its file for each platform.
type Entry struct {
	Files map[Platform]File `json:"files"`
}

// Source is one source kit.yml names, opened.
type Source interface {
	// Name is the name kit.yml gives it.
	Name() string
	// Kind is its kind.
	Kind() string
	// Read gives what the source holds of a tool now.
	Read(ctx context.Context, id string) (Read, error)
	// Versions gives the tool's versions, newest first.
	Versions(ctx context.Context, id string) ([]string, error)
	// Entry gives one version of the tool.
	Entry(ctx context.Context, id, version string) (Entry, error)
}

// Desk is what a source reads through.
type Desk struct {
	Releases  ports.Releases
	Downloads ports.Downloads
	Processes ports.Processes
	Files     ports.Files
}

// ErrCannotList is a source's refusal to list a tool's versions: a pin of it takes an exact version alone.
var ErrCannotList = errors.New("the source cannot list the tool's versions, so a pin of it takes an exact version")

// NoEntry is a source's answer for a tool it holds nothing of: what holds its entries, with the verb, and the id.
type NoEntry struct{ Holds, ID string }

func (e *NoEntry) Error() string { return e.Holds + " no " + e.ID }

// Open opens each source kit.yml names, by its name. It refuses a kind it does not know, and a setting the kind
// does not take.
func Open(configs []Config, desk Desk) (map[string]Source, error) {
	open := map[string]Source{}
	for _, c := range configs {
		var s Source
		var err error
		switch c.Kind {
		case "kit":
			s, err = openKit(c, desk)
		case "github":
			s, err = openGitHub(c, desk)
		default:
			err = fmt.Errorf("the source %s is of the kind %s, and kit knows the kinds github and kit", c.Name, c.Kind)
		}
		if err != nil {
			return nil, err
		}
		open[c.Name] = s
	}
	return open, nil
}

// settled refuses each setting a kind does not take.
func settled(c Config, takes ...string) error {
	for _, key := range slices.Sorted(maps.Keys(c.Settings)) {
		if !slices.Contains(takes, key) {
			return fmt.Errorf("the source %s takes no setting %s", c.Name, key)
		}
	}
	return nil
}

// digestOf gives a sha256 as a lock writes it: "sha256:<hex>".
func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
