package toolchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/ports"
	"github.com/empowerite/kit/internal/sources"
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

// programName is the name of a program kit puts on the PATH, as a link in .kit/bin: a name of a file, which cannot
// leave the folder.
var programName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// Resolve locks a pin at its version from the entry its source gives: it reads each release once, and for each
// platform it downloads the file, takes its digest, holds it to the digest GitHub keeps and to the checksum the tool
// publishes, where there are any, and takes the digest of the whole tree it holds, and each program's own. A digest that nothing confirms is refused,
// unless unconfirmed.
func Resolve(ctx context.Context, releases ports.Releases, downloads ports.Downloads, pin sources.Pin,
	read sources.Read, e sources.Entry, unconfirmed bool) (Locked, error) {
	l := Locked{Pin: pin.String(), Version: pin.Version, Source: read, Entry: e, Files: map[sources.Platform]LockedFile{}}
	seen := map[sources.Asset]map[string]ports.Asset{}
	for _, p := range sources.Platforms {
		refuse := func(format string, a ...any) (Locked, error) {
			return Locked{}, fmt.Errorf("%s for %s: %s", pin, p, fmt.Sprintf(format, a...))
		}
		f, ok := e.Files[p]
		if !ok {
			return refuse("the source gives no file for it")
		}
		file := path.Base(f.URL)
		var asset ports.Asset
		var assets map[string]ports.Asset
		if r := f.Release; r != nil {
			at := sources.Asset{Repo: r.Repo, Tag: r.Tag}
			var ok bool
			if assets, ok = seen[at]; !ok {
				var err error
				if assets, err = releases.Assets(ctx, r.Repo, r.Tag); err != nil {
					return Locked{}, fmt.Errorf("%s: %v", pin, err)
				}
				seen[at] = assets
			}
			if asset, ok = assets[r.Name]; !ok {
				return refuse("github: %s %s has no file %s", r.Repo, r.Tag, r.Name)
			}
			if !released(asset.URL, r.Repo, r.Tag, r.Name) || asset.URL != f.URL {
				return refuse("GitHub gives %s's address as %s, which is not that of a file of the release", r.Name, asset.URL)
			}
		}
		body, err := downloads.Get(ctx, f.URL, fileLimit)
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
		if f.Checksums != "" {
			if r := f.Release; r != nil {
				name := path.Base(f.Checksums)
				if sums, ok := assets[name]; !ok || !released(f.Checksums, r.Repo, r.Tag, name) || sums.URL != f.Checksums {
					return refuse("the file of checksums %s is no file of %s %s", f.Checksums, r.Repo, r.Tag)
				}
			}
			published, err := publishedSum(ctx, downloads, f.Checksums, file)
			switch {
			case err != nil:
				return refuse("%v", err)
			case published != got:
				return refuse("%s was downloaded with the digest %s, and %s publishes %s", file, got, pin.ID, published)
			}
			confirmed = append(confirmed, "published")
		}
		if len(confirmed) == 0 && !unconfirmed {
			return refuse("nothing confirms the digest of %s: GitHub keeps none, and %s publishes none. "+
				"--unconfirmed pins it on kit's own download alone", file, pin.ID)
		}
		nodes, bodies, err := Unpack(file, f.Format, body)
		if err != nil {
			return refuse("%v", err)
		}
		locked := LockedFile{URL: f.URL, Digest: got, Tree: TreeDigest(nodes), Programs: map[string]LockedProgram{},
			Confirmed: confirmed}
		for _, name := range slices.Sorted(maps.Keys(f.Programs)) {
			if !programName.MatchString(name) {
				return refuse("%q is no name for a program: kit links each program in .kit/bin by its name", name)
			}
			bytes, err := programIn(file, nodes, bodies, f.Programs[name])
			if err != nil {
				return refuse("%v", err)
			}
			locked.Programs[name] = LockedProgram{f.Programs[name], digestOf(bytes)}
		}
		l.Files[p] = locked
	}
	return l, nil
}

// publishedSum gives the checksum a tool publishes of a file, from the file of checksums at the address given. A
// file of checksums of its own, whose name holds the file's, may give the sha256 alone on its line; one the whole
// release shares, as a checksums.txt, must name the file beside it.
func publishedSum(ctx context.Context, downloads ports.Downloads, address, file string) (string, error) {
	text, err := downloads.Get(ctx, address, checksumLimit)
	if err != nil {
		return "", err
	}
	alone := strings.Contains(path.Base(address), strings.TrimSuffix(strings.TrimSuffix(file, ".tar.gz"), ".zip"))
	for _, line := range strings.Split(string(text), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && len(fields[0]) == 64 &&
			((alone && len(fields) == 1) || (len(fields) > 1 && strings.TrimPrefix(fields[len(fields)-1], "*") == file)) {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				return "sha256:" + strings.ToLower(fields[0]), nil
			}
		}
	}
	return "", fmt.Errorf("%s holds no checksum of %s", path.Base(address), file)
}
