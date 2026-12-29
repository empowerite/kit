package sources

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/data"
)

var ctx = context.Background()

// yml is kit.yml with the text given.
func yml(text string) data.Source { return data.Source{Name: "kit.yml", Text: []byte(text)} }

func TestParsePinReadsSourceIDAndVersion(t *testing.T) {
	for text, want := range map[string]Pin{
		"aqua:rhysd/actionlint@1.7":        {Source: "aqua", ID: "rhysd/actionlint", Version: "1.7"},
		"kit:shellcheck@0.11.0":            {Source: "kit", ID: "shellcheck", Version: "0.11.0"},
		"npm:@biomejs/biome@2.1.0":         {Source: "npm", ID: "@biomejs/biome", Version: "2.1.0"},
		"aqua:gitlab.com/gitlab-org/cli@1": {Source: "aqua", ID: "gitlab.com/gitlab-org/cli", Version: "1"},
		"kit:python@latest":                {Source: "kit", ID: "python", Version: "latest"},
		"github:terror/just-lsp":           {Source: "github", ID: "terror/just-lsp"},
		"npm:@scope/pkg":                   {Source: "npm", ID: "@scope/pkg"},
	} {
		got, err := ParsePin(text)
		if err != nil || got != want {
			t.Errorf("ParsePin(%s) = %+v, %v; want %+v", text, got, err, want)
		}
		if got.String() != text {
			t.Errorf("ParsePin(%s).String() = %s", text, got.String())
		}
	}
	pin, _ := ParsePin("aqua:rhysd/actionlint@1.7")
	if pin.Key() != "aqua:rhysd/actionlint" {
		t.Errorf("Key = %s; want aqua:rhysd/actionlint", pin.Key())
	}
	for _, text := range []string{"aqua:", "aqua:@1.7", "aqua:x@", "Aqua:x@1", "aqua:x@1 2", "aqua:x y@1", ":x@1",
		"aqua:x@1@2", "aqua:/x@1"} {
		if _, err := ParsePin(text); err == nil || !strings.Contains(err.Error(), "a pin is <source>:<id>@<version>") {
			t.Errorf("ParsePin(%q) gave %v; want it refused, with the shape of a pin", text, err)
		}
	}
}

func TestParsePinRefusesAPinWithNoSource(t *testing.T) {
	_, err := ParsePin("actionlint@1.7")
	if err == nil || err.Error() != "actionlint@1.7: a pin names its source, as aqua:rhysd/actionlint@1.7" {
		t.Errorf("ParsePin gave %v; want it refused, as a pin that names no source", err)
	}
}

func TestReadConfigsReadsTheSourcesAndThePins(t *testing.T) {
	configs, pins, err := ReadConfigs(yml("sources:\n  kit:\n    kind: kit\n  mine:\n    kind: github\n" +
		"    entries:\n      me/mine:\n        tag: v{version}\n        program: mine\n" +
		"        files: {darwin/arm64: m.zip, darwin/amd64: m.zip, linux/arm64: m.zip, linux/amd64: m.zip}\n" +
		"tools:\n  - mine:me/mine@2.0\n  - kit:shellcheck@0.11.0\n"))
	if err != nil {
		t.Fatalf("ReadConfigs gave %v", err)
	}
	if len(configs) != 2 || configs[0].Name != "kit" || configs[0].Kind != "kit" || len(configs[0].Settings) != 0 ||
		configs[1].Name != "mine" || configs[1].Kind != "github" || configs[1].Settings["entries"] == nil {
		t.Errorf("ReadConfigs gave the configs %+v", configs)
	}
	want := []Pin{{Source: "kit", ID: "shellcheck", Version: "0.11.0"}, {Source: "mine", ID: "me/mine", Version: "2.0"}}
	if !reflect.DeepEqual(pins, want) {
		t.Errorf("ReadConfigs gave the pins %+v; want them sorted by key, %+v", pins, want)
	}
}

func TestReadConfigsOfNoFileIsNothing(t *testing.T) {
	for _, text := range []string{"", "# nothing yet\n"} {
		if configs, pins, err := ReadConfigs(yml(text)); configs != nil || pins != nil || err != nil {
			t.Errorf("ReadConfigs(%q) = %v, %v, %v; want nothing", text, configs, pins, err)
		}
	}
}

func TestReadConfigsRefusesAPinOfASourceKitYMLDoesNotName(t *testing.T) {
	_, _, err := ReadConfigs(yml("sources:\n  kit:\n    kind: kit\ntools:\n  - kit:shellcheck@0.11.0\n  - aqua:rhysd/actionlint@1.7\n"))
	if err == nil || err.Error() != "kit.yml:6: tools[1]: aqua:rhysd/actionlint@1.7 names the source aqua, "+
		"and sources: names no aqua" {
		t.Errorf("ReadConfigs gave %v; want the pin refused at its line", err)
	}
}

func TestReadConfigsRefusesTwoPinsOfOneKey(t *testing.T) {
	_, _, err := ReadConfigs(yml("sources:\n  kit:\n    kind: kit\ntools:\n  - kit:shellcheck@0.11.0\n  - kit:shellcheck@0.10.0\n"))
	if err == nil || err.Error() != "kit.yml:6: tools[1]: kit:shellcheck@0.10.0 pins kit:shellcheck, "+
		"which line 5 pins already: a tool is pinned once" {
		t.Errorf("ReadConfigs gave %v; want the second pin refused", err)
	}
}

func TestReadConfigsRefusesWhatIsNoPin(t *testing.T) {
	for text, want := range map[string]string{
		"sources:\n  kit:\n    kind: kit\ntools:\n  - shellcheck@0.11.0\n":                    "kit.yml:5: tools[0]: shellcheck@0.11.0: a pin names its source",
		"sources:\n  kit:\n    kind: kit\ntools:\n  - kit:shellcheck\n":                       "kit.yml:5: tools[0]: kit:shellcheck names no version",
		"sources:\n  kit:\n    kind: kit\ntools:\n  - kit:shellcheck@1.x\n":                   `kit.yml:5: tools[0]: "1.x" is no version kit takes`,
		"sources:\n  kit:\n    kind: kit\ntools:\n  - {pin: kit:shellcheck@1, install: uv}\n": "kit.yml:5: tools[0]: kit:shellcheck@1 takes install: uv, and a source of kind kit installs nothing itself",
		"sources:\n  kit:\n    kind: kit\ntools:\n  - 1.10\n":                                 "kit.yml:5: tools.0: ",
		"sources:\n  kit:\n    kind: rpm\n":                                                   "kit.yml:3: sources.kit.kind: ",
		"[a]\n":                                                                               "kit.yml:1: got array, want object",
		"tools:\n  - [\n":                                                                     "kit.yml:",
	} {
		if _, _, err := ReadConfigs(yml(text)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("ReadConfigs(%q) gave %v; want %q", text, err, want)
		}
	}
}

func TestReadConfigsGivesTheFirstShapesNewLines(t *testing.T) {
	_, _, err := ReadConfigs(yml("tools:\n  shellcheck: 0.11.0\n"))
	var first *FirstShape
	if !errors.As(err, &first) || first.Text != "sources:\n  kit:\n    kind: kit\ntools:\n  - kit:shellcheck@0.11.0\n" {
		t.Fatalf("ReadConfigs of the first shape gave %v; want the new lines", err)
	}
	if !strings.Contains(err.Error(), "kit tools lock writes it so:\n\n  sources:\n    kit:\n") {
		t.Errorf("the first shape's error says %q; want the lines, and what writes them", err)
	}
	if _, _, err := ReadConfigs(yml(first.Text)); err != nil {
		t.Errorf("the new lines do not read: %v", err)
	}
	// A tool with an entry of the repository's own takes it to a github source, keyed by its repository.
	_, _, err = ReadConfigs(yml("# my kit\ntools:\n  shellcheck: 0.11.0\n  mine:\n    version: \"2.0\"\n    github: me/mine\n" +
		"    tag: v{version}\n    program: mine\n" +
		"    files: {darwin/arm64: m.zip, darwin/amd64: m.zip, linux/arm64: m.zip, linux/amd64: m.zip}\n"))
	if !errors.As(err, &first) || !strings.HasPrefix(first.Text, "# my kit\nsources:\n  kit:\n    kind: kit\n  github:\n"+
		"    kind: github\n    entries:\n      me/mine:\n        tag: v{version}\n        program: mine\n") ||
		!strings.HasSuffix(first.Text, "tools:\n  - kit:shellcheck@0.11.0\n  - github:me/mine@2.0\n") {
		t.Fatalf("ReadConfigs of an entry of the repository's own gave %v", err)
	}
	configs, pins, err := ReadConfigs(yml(first.Text))
	if err != nil || len(configs) != 2 || len(pins) != 2 {
		t.Errorf("its new lines read as %v, %v, %v", configs, pins, err)
	}
	// Only the repository's own entries: no kit source.
	_, _, err = ReadConfigs(yml("tools:\n  mine:\n    version: \"1\"\n    github: me/mine\n    tag: v{version}\n    program: mine\n" +
		"    files: {darwin/arm64: m.zip, darwin/amd64: m.zip, linux/arm64: m.zip, linux/amd64: m.zip}\n"))
	if !errors.As(err, &first) || strings.Contains(first.Text, "kind: kit") {
		t.Errorf("ReadConfigs of entries of the repository's own alone gave %v", err)
	}
}

func TestKitKindGivesTheEntryOfKitsList(t *testing.T) {
	releases := &fake.Releases{}
	releases.Put("koalaman/shellcheck", "v0.11.0", "a", "https://x/a", "")
	open, err := Open([]Config{{Name: "kit", Kind: "kit"}}, Desk{Releases: releases})
	if err != nil {
		t.Fatal(err)
	}
	s := open["kit"]
	if s.Name() != "kit" || s.Kind() != "kit" {
		t.Errorf("the source is %s, of kind %s", s.Name(), s.Kind())
	}
	e, err := s.Entry(ctx, "shellcheck", "0.11.0")
	if err != nil {
		t.Fatal(err)
	}
	tag := "https://github.com/koalaman/shellcheck/releases/download/v0.11.0/"
	want := File{URL: tag + "shellcheck-v0.11.0.linux.x86_64.tar.gz", Format: "tar.gz",
		Release:  &Asset{Repo: "koalaman/shellcheck", Tag: "v0.11.0", Name: "shellcheck-v0.11.0.linux.x86_64.tar.gz"},
		Programs: map[string]string{"shellcheck": "shellcheck-v0.11.0/shellcheck"}}
	if len(e.Files) != 4 || !reflect.DeepEqual(e.Files["linux/amd64"], want) {
		t.Errorf("Entry gave for linux/amd64 %+v; want %+v", e.Files["linux/amd64"], want)
	}
	lychee, _ := s.Entry(ctx, "lychee", "0.24.2")
	if f := lychee.Files["darwin/arm64"]; f.Checksums != "https://github.com/lycheeverse/lychee/releases/download/"+
		"lychee-v0.24.2/lychee-aarch64-apple-darwin.tar.gz.sha256" || f.Programs["lychee"] != "lychee-aarch64-apple-darwin/lychee" {
		t.Errorf("Entry gave for lychee on darwin/arm64 %+v", f)
	}
	read, err := s.Read(ctx, "shellcheck")
	other, _ := s.Read(ctx, "lychee")
	if err != nil || read.Kind != "kit" || !strings.HasPrefix(read.Digest, "sha256:") || read == other {
		t.Errorf("Read = %+v, %v; want the digest of shellcheck's entry alone", read, err)
	}
	if versions, err := s.Versions(ctx, "shellcheck"); err != nil || !reflect.DeepEqual(versions, []string{"0.11.0"}) {
		t.Errorf("Versions = %v, %v; want the newest", versions, err)
	}
	var none *NoEntry
	for _, err := range []error{
		func() error { _, err := s.Entry(ctx, "nothing", "1"); return err }(),
		func() error { _, err := s.Read(ctx, "nothing"); return err }(),
		func() error { _, err := s.Versions(ctx, "nothing"); return err }(),
	} {
		if !errors.As(err, &none) || err.Error() != "kit's list holds no nothing" {
			t.Errorf("an id kit's list does not hold gave %v", err)
		}
	}
	if _, err := s.Versions(ctx, "lychee"); err == nil || !strings.Contains(err.Error(), "has no release") {
		t.Errorf("Versions of a tool with no release gave %v", err)
	}
	releases.Put("lycheeverse/lychee", "v1", "a", "https://x/a", "")
	if _, err := s.Versions(ctx, "lychee"); err == nil || err.Error() != "no release of lycheeverse/lychee has a tag that lychee-v{version} names" {
		t.Errorf("Versions of tags its entry does not name gave %v", err)
	}
}

func TestVersionsReadsTagsByThePrefixAndSkipsTheRest(t *testing.T) {
	releases := &fake.Releases{Pre: map[string]bool{"lycheeverse/lychee lychee-v0.25.0": true}}
	for _, tag := range []string{"lychee-v0.24.0", "lychee-v0.9.1", "lychee-lib-v0.20.0", "latest", "nightly", "lychee-v0.25.0", "lychee-vnext"} {
		releases.Put("lycheeverse/lychee", tag, "a", "https://x/a", "")
	}
	open, err := Open([]Config{{Name: "kit", Kind: "kit"}}, Desk{Releases: releases})
	if err != nil {
		t.Fatal(err)
	}
	versions, err := open["kit"].Versions(ctx, "lychee")
	if want := []string{"0.24.0", "0.9.1"}; err != nil || !reflect.DeepEqual(versions, want) {
		t.Errorf("Versions = %v, %v; want %v: the tags the entry names, newest first, and no pre-release", versions, err, want)
	}
}

func TestKitsListNamesAllFourPlatformsForEveryTool(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatalf("List gave the error %v", err)
	}
	for name, e := range list {
		for _, p := range Platforms {
			if e.Files[p] == "" {
				t.Errorf("kit's entry of %s names no file for %s", name, p)
			}
		}
	}
}

func TestATemplatesDirIsTheFileWithoutWhatSaysItsFormat(t *testing.T) {
	for file, want := range map[string]string{"x-1.0.tar.gz": "x-1.0", "x-1.0.tgz": "x-1.0", "x-1.0.tar.xz": "x-1.0",
		"x-1.0.zip": "x-1.0", "x-1.0.gz": "x-1.0", "x-1.0": "x-1.0"} {
		e := Template{GitHub: "me/x", Tag: "{version}", Files: map[Platform]string{"linux/amd64": file}, Program: "{dir}/x"}.At("1.0")
		if got := e.Files["linux/amd64"].Programs["x"]; got != want+"/x" {
			t.Errorf("{dir}/x of %s is %q; want %q", file, got, want+"/x")
		}
	}
}

func TestATemplateNamesEachFilesFormatByItsName(t *testing.T) {
	for file, want := range map[string]string{"a.tar.gz": "tar.gz", "a.tgz": "tgz", "a.tar.xz": "tar.xz", "a.zip": "zip",
		"a.gz": "gz", "jq-linux-amd64": "raw", "jq-1.8.1": "raw"} {
		e := Template{GitHub: "me/a", Tag: "{version}", Files: map[Platform]string{"linux/amd64": file}, Program: "a"}.At("1.0")
		if got := e.Files["linux/amd64"].Format; got != want {
			t.Errorf("the format of %s is %q; want %q", file, got, want)
		}
	}
}

func TestGithubKindGivesTheEntryItsSettingsHold(t *testing.T) {
	configs, _, err := ReadConfigs(yml("sources:\n  mine:\n    kind: github\n    entries:\n      me/mine:\n" +
		"        tag: mine-{version}\n        program: \"{dir}/mine\"\n        checksums: checksums.txt\n" +
		"        files: {darwin/arm64: m-a.zip, darwin/amd64: m-b.zip, linux/arm64: m-c.tar.gz, linux/amd64: m-d.tar.gz}\n"))
	if err != nil {
		t.Fatal(err)
	}
	mine := &fake.Releases{}
	mine.Put("me/mine", "mine-2.0", "a", "https://x/a", "")
	open, err := Open(configs, Desk{Releases: mine})
	if err != nil {
		t.Fatal(err)
	}
	s := open["mine"]
	e, err := s.Entry(ctx, "me/mine", "2.0")
	address := "https://github.com/me/mine/releases/download/mine-2.0/"
	want := File{URL: address + "m-c.tar.gz", Format: "tar.gz", Checksums: address + "checksums.txt",
		Release: &Asset{Repo: "me/mine", Tag: "mine-2.0", Name: "m-c.tar.gz"}, Programs: map[string]string{"mine": "m-c/mine"}}
	if err != nil || s.Kind() != "github" || !reflect.DeepEqual(e.Files["linux/arm64"], want) {
		t.Errorf("Entry = %+v, %v; want for linux/arm64 %+v", e.Files["linux/arm64"], err, want)
	}
	if e.Files["darwin/arm64"].Format != "zip" {
		t.Errorf("the format of m-a.zip is %q", e.Files["darwin/arm64"].Format)
	}
	if versions, err := s.Versions(ctx, "me/mine"); err != nil || !reflect.DeepEqual(versions, []string{"2.0"}) {
		t.Errorf("Versions = %v, %v", versions, err)
	}
	if read, err := s.Read(ctx, "me/mine"); err != nil || read.Kind != "github" || read.Digest == "" {
		t.Errorf("Read = %+v, %v", read, err)
	}
	if _, err := s.Entry(ctx, "me/other", "1"); err == nil || err.Error() != "the entries of the source mine hold no me/other" {
		t.Errorf("an id the source does not hold gave %v", err)
	}
}

func TestOpenRefusesAKindItDoesNotKnow(t *testing.T) {
	for _, c := range []struct {
		configs []Config
		want    string
	}{
		{[]Config{{Name: "rpm", Kind: "rpm"}}, "the source rpm is of the kind rpm, and kit knows the kinds github and kit"},
		{[]Config{{Name: "kit", Kind: "kit", Settings: map[string]any{"at": "v1"}}}, "the source kit takes no setting at"},
		{[]Config{{Name: "mine", Kind: "github"}}, "the source mine takes entries:, and has none"},
		{[]Config{{Name: "mine", Kind: "github", Settings: map[string]any{"entries": map[string]any{}, "at": "v1"}}},
			"the source mine takes no setting at"},
		{[]Config{{Name: "mine", Kind: "github", Settings: map[string]any{"entries": "none"}}}, "the source mine: entries: "},
	} {
		if _, err := Open(c.configs, Desk{}); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("Open(%+v) gave %v; want %q", c.configs, err, c.want)
		}
	}
}

func TestTheFirstShapesNewLinesKeepItsComments(t *testing.T) {
	_, _, err := ReadConfigs(yml("tools:\n  # lints bin/\n  shellcheck: 0.11.0 # pinned for #12\n  mine: # our own\n" +
		"    version: \"2.0\"\n    github: me/mine\n    tag: v{version}\n    program: mine\n" +
		"    files: {darwin/arm64: m.zip, darwin/amd64: m.zip, linux/arm64: m.zip, linux/amd64: m.zip}\n"))
	var first *FirstShape
	if !errors.As(err, &first) {
		t.Fatalf("ReadConfigs of the first shape gave %v", err)
	}
	for _, want := range []string{"  # lints bin/\n  - kit:shellcheck@0.11.0 # pinned for #12\n", "  - github:me/mine@2.0 # our own\n"} {
		if !strings.Contains(first.Text, want) {
			t.Errorf("the new lines are %q; want %q in them", first.Text, want)
		}
	}
}

func TestTheFirstShapesToolsOfOneRepositoryTakeASourceEach(t *testing.T) {
	// The first shape gave two programs of one release as two tools; the second takes the second from a source of
	// its own, since a source holds one entry for each repository.
	entry := "    github: me/r\n    tag: v{version}\n" +
		"    files: {darwin/arm64: r.zip, darwin/amd64: r.zip, linux/arm64: r.zip, linux/amd64: r.zip}\n"
	_, _, err := ReadConfigs(yml("tools:\n  a:\n    version: \"1\"\n    program: a\n" + entry + "  b:\n    version: \"1\"\n    program: b\n" + entry))
	var first *FirstShape
	if !errors.As(err, &first) || !strings.HasSuffix(first.Text, "tools:\n  - github:me/r@1\n  - github-2:me/r@1\n") ||
		!strings.Contains(first.Text, "  github-2:\n    kind: github\n    entries:\n      me/r:\n        program: b\n") {
		t.Fatalf("ReadConfigs of two tools of one repository gave %v", err)
	}
	if _, pins, err := ReadConfigs(yml(first.Text)); err != nil || len(pins) != 2 {
		t.Errorf("the new lines read as %v, %v", pins, err)
	}
}

func TestReadConfigsRefusesToolsOfTheFirstShapeBesideSources(t *testing.T) {
	_, _, err := ReadConfigs(yml("x: tools\nsources:\n  kit:\n    kind: kit\ntools:\n  shellcheck: 0.11.0\n"))
	if err == nil || err.Error() != "kit.yml:5: tools: maps names to versions, and sources: is in kit.yml already: "+
		"write tools: as a list of pins, each naming one of its sources, as - kit:shellcheck@0.11.0" {
		t.Errorf("ReadConfigs of a kit.yml with sources: and tools: of the first shape gave %v", err)
	}
}
