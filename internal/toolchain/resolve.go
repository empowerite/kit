package toolchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"github.com/empowerite/kit/internal/ports"
)

// digestOf gives a sha256 as a lock writes it: "sha256:<hex>".
func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// released says whether an address is the one GitHub gives a file of a repository's release with that tag, so that
// a lock names the very file its entry does.
func released(address, repo, tag, file string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.Host == "github.com" && u.RawQuery == "" &&
		u.Path == "/"+repo+"/releases/download/"+tag+"/"+file
}

// Resolve locks a tool at a version: it reads the release once, and for each platform it downloads the file, takes
// its digest, holds it to the digest GitHub keeps and to the checksum the tool publishes, where there are any, and
// takes the program's own digest. A digest that nothing confirms is refused, unless unconfirmed.
func Resolve(ctx context.Context, releases ports.Releases, downloads ports.Downloads, name, version string, e Entry,
	unconfirmed bool) (Locked, error) {
	l := Locked{Version: version, Entry: e, Files: map[Platform]LockedFile{}}
	tag := expand(e.Tag, version, "")
	assets, err := releases.Assets(ctx, e.GitHub, tag)
	if err != nil {
		return Locked{}, fmt.Errorf("%s %s: %v", name, version, err)
	}
	for _, p := range Platforms {
		file := expand(e.Files[p], version, "")
		refuse := func(format string, a ...any) (Locked, error) {
			return Locked{}, fmt.Errorf("%s %s for %s: %s", name, version, p, fmt.Sprintf(format, a...))
		}
		asset, ok := assets[file]
		switch {
		case !ok:
			return refuse("github: %s %s has no file %s", e.GitHub, tag, file)
		case !released(asset.URL, e.GitHub, tag, file):
			return refuse("GitHub gives %s's address as %s, which is not that of a file of the release", file, asset.URL)
		}
		body, err := downloads.Get(ctx, asset.URL, fileLimit)
		if err != nil {
			return refuse("%v", err)
		}
		got := digestOf(body)
		confirmed := []string{}
		if asset.Digest != "" {
			if asset.Digest != got {
				return refuse("%s was downloaded with the digest %s, and GitHub keeps %s", file, got, asset.Digest)
			}
			confirmed = append(confirmed, "github")
		}
		if e.Checksums != "" {
			published, err := publishedSum(ctx, downloads, assets, e.Checksums, version, file)
			switch {
			case err != nil:
				return refuse("%v", err)
			case published != got:
				return refuse("%s was downloaded with the digest %s, and %s publishes %s", file, got, name, published)
			}
			confirmed = append(confirmed, "published")
		}
		if len(confirmed) == 0 && !unconfirmed {
			return refuse("nothing confirms the digest of %s: GitHub keeps none, and %s publishes none. "+
				"--unconfirmed pins it on kit's own download alone", file, name)
		}
		program := expand(e.Program, version, file)
		bytes, err := extract(file, body, program)
		if err != nil {
			return refuse("%v", err)
		}
		l.Files[p] = LockedFile{asset.URL, got, program, digestOf(bytes), confirmed}
	}
	return l, nil
}

// publishedSum gives the checksum a tool publishes of a file, from the release's file of checksums that the entry's
// template names. A file of checksums of its own, whose name holds {file}, may give the sha256 alone on its line; one
// the whole release shares, as a checksums.txt, must name the file beside it.
func publishedSum(ctx context.Context, downloads ports.Downloads, assets map[string]ports.Asset, template, version,
	file string) (string, error) {
	sums := expand(template, version, file)
	asset, ok := assets[sums]
	if !ok {
		return "", fmt.Errorf("the release has no file %s", sums)
	}
	text, err := downloads.Get(ctx, asset.URL, checksumLimit)
	if err != nil {
		return "", err
	}
	alone := strings.Contains(template, "{file}") || strings.Contains(template, "{dir}")
	for _, line := range strings.Split(string(text), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && len(fields[0]) == 64 &&
			((alone && len(fields) == 1) || (len(fields) > 1 && strings.TrimPrefix(fields[len(fields)-1], "*") == file)) {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				return "sha256:" + strings.ToLower(fields[0]), nil
			}
		}
	}
	return "", fmt.Errorf("%s holds no checksum of %s", sums, file)
}
