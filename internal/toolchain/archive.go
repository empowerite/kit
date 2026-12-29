package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/ulikunitz/xz"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// The most kit takes, in bytes: a file of a release, a file inside one, all the files of its tree together, and a
// release's file of checksums. Tests make them smaller.
var (
	fileLimit     int64 = 1 << 30
	programLimit  int64 = 1 << 30
	treeLimit     int64 = 2 << 30
	checksumLimit int64 = 16 << 20
)

// links is the most links kit follows along one path, as a system follows no more than some such number; linkLimit
// is the most bytes a zip's link may lead to, as a system's paths are no longer.
const (
	links     = 40
	linkLimit = 4096
)

// Unpack gives the tree a tool's file holds, by its format: each file and link in it, sorted by path, and each file's
// bytes, by its path. raw is a program alone, kept under the file's own name, and gz one gzipped, under the name
// without .gz; tgz, tar.gz, and tar.xz are tars, and zip is a zip. A file is kept runnable where any of its mode's
// execute bits is set, and read-only, as the cache holds it; a folder is no node of its own. It refuses a path that
// leaves the tree, a link that leads out of it, a hard link, and a special file, each by its name.
func Unpack(name, format string, body []byte) ([]Node, map[string][]byte, error) {
	t := &unpacked{name: name, files: map[string][]byte{}}
	var err error
	switch format {
	case "raw":
		err = t.file(name, 0o755, bytes.NewReader(body))
	case "gz":
		var z *gzip.Reader
		if z, err = gzip.NewReader(bytes.NewReader(body)); err == nil {
			err = t.file(strings.TrimSuffix(name, ".gz"), 0o755, z)
		}
	case "tgz", "tar.gz":
		var z *gzip.Reader
		if z, err = gzip.NewReader(bytes.NewReader(body)); err == nil {
			err = t.tar(z)
		}
	case "tar.xz":
		var x *xz.Reader
		if x, err = xz.NewReader(bytes.NewReader(body)); err == nil {
			err = t.tar(x)
		}
	case "zip":
		err = t.zip(body)
	default:
		return nil, nil, fmt.Errorf("%s is packed as %q, and kit reads raw, gz, tgz, tar.gz, tar.xz, and zip alone",
			name, format)
	}
	if err == nil {
		err = t.whole()
	}
	if err != nil {
		var refused refusal
		if !errors.As(err, &refused) {
			err = fmt.Errorf("%s: %w", name, err)
		}
		return nil, nil, err
	}
	return t.nodes, t.files, nil
}

// refusal is what kit refuses of an archive, said whole: an error that is not one says what broke as it was read.
type refusal struct{ said string }

func (r refusal) Error() string { return r.said }

// unpacked is a tree as Unpack reads it: the archive's name, its nodes so far, each file's bytes, and how many bytes
// they hold together.
type unpacked struct {
	name  string
	nodes []Node
	files map[string][]byte
	size  int64
}

func (t *unpacked) refuse(format string, a ...any) error {
	return refusal{t.name + " " + fmt.Sprintf(format, a...)}
}

// at gives the path an entry takes in the tree, as its archive names it, and refuses one that leaves the tree, or
// that kit cannot write in a tree's digest.
func (t *unpacked) at(raw string) (string, error) {
	p := path.Clean(raw)
	switch {
	case !speakable(raw):
		return "", t.refuse("holds %q, a name kit cannot write in a tree's digest", raw)
	case path.IsAbs(raw) || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "", t.refuse("holds %s, whose path leads out of the tree", raw)
	}
	return p, nil
}

// speakable says whether a name can stand in a line of a tree's digest: one that holds no control character, which
// could end the line, nor " -> ", which says where a link leads.
func speakable(name string) bool {
	control := func(r rune) bool { return r < 0x20 || r == 0x7f }
	return !strings.Contains(name, " -> ") && !strings.ContainsFunc(name, control)
}

// ascii says whether a name is ASCII alone. A file system that does not tell case apart folds the rest of Unicode
// its own way, as macOS's takes U+13A0 and U+AB70 for one letter where Unicode's folding does not: only for ASCII can
// kit find a link as every such system does.
func ascii(name string) bool {
	return !strings.ContainsFunc(name, func(r rune) bool { return r > 0x7f })
}

// file adds a file at its path in the archive, with its mode, no larger than kit takes.
func (t *unpacked) file(raw string, mode fs.FileMode, r io.Reader) error {
	p, err := t.at(raw)
	if err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(r, programLimit+1))
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", p, err)
	case int64(len(body)) > programLimit:
		return t.refuse("holds %s of more than %d bytes, more than kit takes", p, programLimit)
	}
	if t.size += int64(len(body)); t.size > treeLimit {
		return t.refuse("holds more than %d bytes in all, more than kit takes", treeLimit)
	}
	perm := fs.FileMode(0o444)
	if mode&0o111 != 0 {
		perm = 0o555
	}
	t.nodes = append(t.nodes, Node{Path: p, Mode: perm, Digest: digestOf(body)})
	t.files[p] = body
	return nil
}

// link adds a link at its path in the archive, to where it leads.
func (t *unpacked) link(raw, target string) error {
	p, err := t.at(raw)
	switch {
	case err != nil:
		return err
	case target == "":
		return t.refuse("holds %s, a link that leads nowhere", p)
	case !speakable(target):
		return t.refuse("holds %s, a link to %q, a name kit cannot write in a tree's digest", p, target)
	case !ascii(p) || !ascii(target):
		return t.refuse("holds %s, a link to %s: kit takes a link only where its name and where it leads are ASCII, "+
			"which every file system folds alike", p, target)
	}
	t.nodes = append(t.nodes, Node{Path: p, Mode: fs.ModeSymlink, Link: target})
	return nil
}

// other refuses an entry that is neither a file, a link, nor a folder.
func (t *unpacked) other(raw, what string) error {
	return t.refuse("holds %s, %s: kit takes files and links alone", path.Clean(raw), what)
}

// tar reads a tar's entries.
func (t *unpacked) tar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil && !errors.Is(err, tar.ErrInsecurePath):
			return err
		}
		switch h.Typeflag {
		case tar.TypeReg:
			err = t.file(h.Name, h.FileInfo().Mode(), tr)
		case tar.TypeSymlink:
			err = t.link(h.Name, h.Linkname)
		case tar.TypeDir, tar.TypeXGlobalHeader:
		case tar.TypeLink:
			err = t.other(h.Name, "a hard link")
		default:
			err = t.other(h.Name, "a special file")
		}
		if err != nil {
			return err
		}
	}
}

// zip reads a zip's entries. A link's target is its bytes.
func (t *unpacked) zip(body []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return err
	}
	for _, f := range zr.File {
		mode := f.Mode()
		if mode.IsDir() {
			continue
		}
		if !mode.IsRegular() && mode&fs.ModeSymlink == 0 {
			return t.other(f.Name, "a special file")
		}
		opened, err := f.Open()
		if err != nil {
			return err
		}
		if mode.IsRegular() {
			err = t.file(f.Name, mode, opened)
		} else {
			var target []byte
			target, err = io.ReadAll(io.LimitReader(opened, linkLimit+1))
			switch {
			case err == nil && len(target) > linkLimit:
				err = t.refuse("holds %s, a link to more than %d bytes, more than kit takes", path.Clean(f.Name), linkLimit)
			case err == nil:
				err = t.link(f.Name, string(target))
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// folded gives the name a file system that tells neither case nor two spellings of one letter in Unicode apart, as
// macOS's, takes a path for.
func folded(p string) string { return norm.NFC.String(cases.Fold().String(norm.NFC.String(p))) }

// index gives a tree's nodes by their folded paths.
func index(nodes []Node) map[string]Node {
	byFold := map[string]Node{}
	for _, n := range nodes {
		byFold[folded(n.Path)] = n
	}
	return byFold
}

// whole holds the tree as kit lays it out, on a file system that tells case apart and on one that does not alike:
// something in it, each path once, no two that are one where case is not told apart, none that goes through a file
// or a link, as the system would write through them, and each link leading to a place inside the tree, as the
// system follows it.
func (t *unpacked) whole() error {
	slices.SortStableFunc(t.nodes, func(a, b Node) int { return strings.Compare(a.Path, b.Path) })
	byPath := map[string]bool{}
	for _, n := range t.nodes {
		if byPath[n.Path] {
			return t.refuse("holds %s twice", n.Path)
		}
		byPath[n.Path] = true
	}
	byFold := index(t.nodes)
	for _, n := range t.nodes {
		for dir := path.Dir(n.Path); dir != "."; dir = path.Dir(dir) {
			if above, ok := byFold[folded(dir)]; ok {
				what := "a file"
				if above.Mode&fs.ModeSymlink != 0 {
					what = "a link"
				}
				return t.refuse("holds %s, whose path goes through %s, %s", n.Path, dir, what)
			}
		}
	}
	spelt := map[string]string{}
	for _, n := range t.nodes {
		for p := n.Path; p != "."; p = path.Dir(p) {
			key := folded(p)
			if was, ok := spelt[key]; ok && was != p {
				return t.refuse("holds %s and %s, one name where case is not told apart", was, p)
			}
			spelt[key] = p
		}
	}
	for _, n := range t.nodes {
		if n.Mode&fs.ModeSymlink == 0 {
			continue
		}
		if _, err := follow(byFold, n.Path); err != nil {
			return t.refuse("holds %s, a link to %s, which %v", n.Path, n.Link, err)
		}
	}
	if len(t.files) == 0 {
		return t.refuse("holds no file")
	}
	return nil
}

// follow gives where a path of a tree leads once each link along it is followed, the last one too, as the system
// follows them: a link to a folder leads below that folder, and .. after it leads above that folder, not above the
// link. The tree is by folded path, so that a link is found as a file system that does not tell case apart finds
// it; one named in another case is refused, as the two kinds of file system would follow it apart. It refuses a
// path that leads out of the tree, or through more links than kit follows.
func follow(tree map[string]Node, p string) (string, error) {
	var at []string
	rest := strings.Split(p, "/")
	hops := 0
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(at) == 0 {
				return "", errors.New("leads out of the tree")
			}
			at = at[:len(at)-1]
			continue
		}
		at = append(at, part)
		n, ok := tree[folded(strings.Join(at, "/"))]
		if !ok || n.Mode&fs.ModeSymlink == 0 {
			continue
		}
		if spelt := strings.Join(at, "/"); n.Path != spelt {
			return "", fmt.Errorf("names %s as %s, where case is not told apart", n.Path, spelt)
		}
		if hops++; hops > links {
			return "", fmt.Errorf("leads through more than %d links", links)
		}
		if path.IsAbs(n.Link) {
			return "", errors.New("leads out of the tree")
		}
		at = at[:len(at)-1]
		rest = append(strings.Split(n.Link, "/"), rest...)
	}
	return strings.Join(at, "/"), nil
}

// programIn gives the bytes of a program at a path of a tree, once the links that lead to it are followed: it is a
// file of the tree, and not a folder.
func programIn(name string, nodes []Node, files map[string][]byte, at string) ([]byte, error) {
	p, err := follow(index(nodes), at)
	if err != nil {
		return nil, fmt.Errorf("%s holds no program at %s, which %v", name, at, err)
	}
	if body, ok := files[p]; ok {
		if i := slices.IndexFunc(nodes, func(n Node) bool { return n.Path == p }); nodes[i].Mode&0o111 == 0 {
			return nil, fmt.Errorf("%s holds %s, which may not be run: kit takes a program whose mode lets it run", name, at)
		}
		return body, nil
	}
	for _, n := range nodes {
		if strings.HasPrefix(n.Path, p+"/") {
			return nil, fmt.Errorf("%s holds %s as a folder, and not as a file: kit takes a program that is a file", name, at)
		}
	}
	return nil, fmt.Errorf("%s holds no %s", name, at)
}
