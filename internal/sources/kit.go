package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/empowerite/kit/internal/data"
	"github.com/empowerite/kit/internal/ports"
)

// Template says where a tool's releases are on GitHub, which file of a release is for each platform, where the
// program is inside it, and where the tool publishes its own checksums, if it does. {version}, {file}, and {dir} in
// them are filled in. It is the shape of an entry of kit's list, and of a github source's entries.
type Template struct {
	GitHub    string              `yaml:"github,omitempty" json:"github,omitempty"`
	Tag       string              `yaml:"tag" json:"tag"`
	Files     map[Platform]string `yaml:"files" json:"files"`
	Program   string              `yaml:"program" json:"program"`
	Checksums string              `yaml:"checksums,omitempty" json:"checksums,omitempty"`
}

// List gives kit's own list of tools, by name.
func List() (map[string]Template, error) {
	text, _ := data.Show("tools")
	var file struct {
		Tools map[string]Template `yaml:"tools"`
	}
	err := data.Decode(data.Source{Name: "tools.yml", Text: text}, "tools", &file)
	return file.Tools, err
}

// expand fills a template's holes: {version}, {file}, and {dir}, which is the file's name without what names its
// format, as .tar.gz or .zip.
func expand(template, version, file string) string {
	return strings.NewReplacer("{version}", version, "{file}", file, "{dir}", dirOf(file)).Replace(template)
}

// dirOf gives a file's name without what names its format, as .tar.gz or .zip: the folder its archive most often
// holds.
func dirOf(file string) string {
	if format := formatOf(file); format != "raw" {
		return strings.TrimSuffix(file, "."+format)
	}
	return file
}

// formatOf gives how a file is packed, by its name: a tar in gzip or xz, a zip, one file gzipped, or else the
// program itself.
func formatOf(file string) string {
	for _, format := range []string{"tar.gz", "tgz", "tar.xz", "zip", "gz"} {
		if strings.HasSuffix(file, "."+format) {
			return format
		}
	}
	return "raw"
}

// released gives the address GitHub gives a file of a repository's release with that tag.
func released(repo, tag, file string) string {
	return "https://github.com/" + repo + "/releases/download/" + tag + "/" + file
}

// At gives the template's entry of one version: each platform's file of the release, and the program in it.
func (t Template) At(version string) Entry {
	tag := expand(t.Tag, version, "")
	e := Entry{Files: map[Platform]File{}}
	for p, name := range t.Files {
		file := expand(name, version, "")
		program := expand(t.Program, version, file)
		f := File{URL: released(t.GitHub, tag, file), Format: formatOf(file), Release: &Asset{t.GitHub, tag, file},
			Programs: map[string]string{path.Base(program): program}}
		if t.Checksums != "" {
			f.Checksums = released(t.GitHub, tag, expand(t.Checksums, version, file))
		}
		e.Files[p] = f
	}
	return e
}

// releases is a source whose tools are GitHub releases, each by a template: kit's list, or a github source's own.
type releases struct {
	name, kind string
	holds      string // what holds the templates, and the verb, as an error says it
	templates  map[string]Template
	forge      ports.Releases
}

func (s releases) Name() string { return s.name }
func (s releases) Kind() string { return s.kind }

// template gives the template of a tool.
func (s releases) template(id string) (Template, error) {
	t, ok := s.templates[id]
	if !ok {
		return Template{}, &NoEntry{s.holds, id}
	}
	return t, nil
}

// Read gives the digest of the tool's template, so that a lock made from another template is seen.
func (s releases) Read(_ context.Context, id string) (Read, error) {
	t, err := s.template(id)
	text, _ := json.Marshal(t)
	return Read{Kind: s.kind, Digest: digestOf(text)}, err
}

// Versions gives the versions of the tool's releases, newest first: each tag the template names, less what the
// template puts around {version}. A tag it does not name, as another package's of the same repository, is skipped, and
// so is what is no version, as latest, and a pre-release, which an exact pin names without the list.
func (s releases) Versions(ctx context.Context, id string) ([]string, error) {
	t, err := s.template(id)
	if err != nil {
		return nil, err
	}
	list, err := s.forge.List(ctx, t.GitHub)
	if err != nil {
		return nil, err
	}
	before, after, _ := strings.Cut(t.Tag, "{version}")
	var versions []string
	for _, release := range list {
		version, ok := strings.CutPrefix(release.Tag, before)
		version, okAfter := strings.CutSuffix(version, after)
		if _, err := ParseSpec(version); ok && okAfter && err == nil && version != "latest" && !release.Prerelease {
			versions = append(versions, version)
		}
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("no release of %s has a tag that %s names", t.GitHub, t.Tag)
	}
	return sortedVersions(versions), nil
}

func (s releases) Entry(_ context.Context, id, version string) (Entry, error) {
	t, err := s.template(id)
	return t.At(version), err
}

// openKit opens a source of the kind kit: kit's own list of tools, by their names. It takes no setting.
func openKit(c Config, desk Desk) (Source, error) {
	if err := settled(c); err != nil {
		return nil, err
	}
	list, err := List()
	return releases{c.Name, "kit", "kit's list holds", list, desk.Releases}, err
}
