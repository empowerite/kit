package toolchain

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/empowerite/kit/internal/ports"
)

// Node is one thing of a tool's tree, by its path in the tree: a file, with its mode and its sha256, or a link, with
// where it leads. A folder is no node: the tree's folders are those its paths pass through.
type Node struct {
	Path   string
	Mode   fs.FileMode // a file's permission bits, or fs.ModeSymlink for a link
	Digest string      // a file's sha256, as "sha256:<hex>"
	Link   string      // where a link leads
}

// TreeDigest gives the digest of a tree, which kit.lock holds and the gate's judge takes again by the same rule: one
// line a node, sorted by path, a file as "file <its mode, as 4 octal digits> <its sha256, in hex> <path>", and a link
// as "link <path> -> <where it leads>", each line ending in a newline; the digest is the sha256 of the text.
func TreeDigest(nodes []Node) string {
	sorted := slices.SortedFunc(slices.Values(nodes), func(a, b Node) int { return strings.Compare(a.Path, b.Path) })
	var text strings.Builder
	for _, n := range sorted {
		if n.Mode&fs.ModeSymlink != 0 {
			fmt.Fprintf(&text, "link %s -> %s\n", n.Path, n.Link)
		} else {
			fmt.Fprintf(&text, "file %04o %s %s\n", n.Mode.Perm(), hexOf(n.Digest), n.Path)
		}
	}
	return digestOf([]byte(text.String()))
}

// treeIn gives the tree a folder of the cache holds, as Unpack gives one: each file, with its mode and digest, and
// each link, below the folder. It refuses what is neither a file, a link, nor a folder, and reads nothing of it.
func treeIn(files ports.Files, dir string) ([]Node, error) {
	var nodes []Node
	var walk func(below string) error
	walk = func(below string) error {
		names, err := files.List(dir + "/" + below)
		for _, name := range names {
			if err != nil {
				break
			}
			p := strings.TrimPrefix(below+"/"+name, "/")
			at := dir + "/" + p
			if !speakable(p) {
				err = fmt.Errorf("%s holds %q, a name kit's digest of a tree cannot hold", dir, p)
				break
			}
			var info fs.FileInfo
			if info, err = files.Stat(at); err != nil {
				break
			}
			switch mode := info.Mode(); {
			case mode.IsDir():
				err = walk(p)
			case mode&fs.ModeSymlink != 0:
				var target string
				target, err = files.ReadLink(at)
				if err == nil && !speakable(target) {
					err = fmt.Errorf("%s leads to %q, a name kit's digest of a tree cannot hold", at, target)
				}
				nodes = append(nodes, Node{Path: p, Mode: fs.ModeSymlink, Link: target})
			case mode.IsRegular():
				var body []byte
				body, err = files.Read(at)
				nodes = append(nodes, Node{Path: p, Mode: mode.Perm(), Digest: digestOf(body)})
			default:
				err = fmt.Errorf("%s is neither a file, a link, nor a folder", at)
			}
		}
		return err
	}
	return nodes, walk("")
}
