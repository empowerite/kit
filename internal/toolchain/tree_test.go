package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

// packed is one entry of an archive a test makes: a file, with its mode and bytes, a link, or an entry of another
// kind of tar's, by its flag.
type packed struct {
	name string
	mode int64
	body string
	link string
	flag byte
}

// pack gives an archive of a format that holds each entry given, in order: a tar in gzip or xz, or a zip.
func pack(t *testing.T, format string, entries ...packed) []byte {
	t.Helper()
	var b bytes.Buffer
	if format == "zip" {
		w := zip.NewWriter(&b)
		for _, e := range entries {
			h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
			body := e.body
			switch {
			case e.link != "":
				h.SetMode(fs.ModeSymlink | 0o777)
				body = e.link
			case e.flag == tar.TypeDir:
				h.SetMode(fs.ModeDir | 0o755)
			case e.flag == tar.TypeFifo:
				h.SetMode(fs.ModeNamedPipe | 0o644)
			default:
				h.SetMode(fs.FileMode(e.mode))
			}
			f, err := w.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			f.Write([]byte(body))
		}
		w.Close()
		return b.Bytes()
	}
	var z interface {
		Write([]byte) (int, error)
		Close() error
	}
	if format == "tar.xz" {
		x, err := xz.NewWriter(&b)
		if err != nil {
			t.Fatal(err)
		}
		z = x
	} else {
		z = gzip.NewWriter(&b)
	}
	w := tar.NewWriter(z)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: e.flag, Linkname: e.link}
		switch {
		case e.link != "" && e.flag == 0:
			h.Typeflag, h.Size = tar.TypeSymlink, 0
		case e.flag == 0:
			h.Typeflag = tar.TypeReg
		case e.flag != tar.TypeReg:
			h.Size = 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			w.Write([]byte(e.body))
		}
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

// gzipped gives a file gzipped, alone, as tree-sitter's release gives its program.
func gzipped(body string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write([]byte(body))
	z.Close()
	return b.Bytes()
}

// aTree is what a tool's archive holds in the tests: a program, a file that is no program, a folder's entry, and a
// link to the program.
var aTree = []packed{
	{name: "d/", flag: tar.TypeDir, mode: 0o755},
	{name: "d/prog", mode: 0o755, body: "program"},
	{name: "./d/README", mode: 0o644, body: "read me"},
	{name: "d/bin/prog", link: "../prog"},
}

func TestUnpackReadsEachFormat(t *testing.T) {
	want := []Node{
		{Path: "d/README", Mode: 0o444, Digest: digestOf([]byte("read me"))},
		{Path: "d/bin/prog", Mode: fs.ModeSymlink, Link: "../prog"},
		{Path: "d/prog", Mode: 0o555, Digest: digestOf([]byte("program"))},
	}
	for _, format := range []string{"tgz", "tar.gz", "tar.xz", "zip"} {
		nodes, files, err := Unpack("tool."+format, format, pack(t, format, aTree...))
		if err != nil || !reflect.DeepEqual(nodes, want) || string(files["d/prog"]) != "program" ||
			string(files["d/README"]) != "read me" || len(files) != 2 {
			t.Errorf("Unpack of a %s = %v, %q, %v; want the tree", format, nodes, files, err)
		}
	}
	nodes, files, err := Unpack("jq-linux-amd64", "raw", []byte("jq"))
	if err != nil || !reflect.DeepEqual(nodes, []Node{{Path: "jq-linux-amd64", Mode: 0o555, Digest: digestOf([]byte("jq"))}}) ||
		string(files["jq-linux-amd64"]) != "jq" {
		t.Errorf("Unpack of a raw file = %v, %q, %v; want the file alone, runnable", nodes, files, err)
	}
	nodes, files, err = Unpack("tree-sitter-linux-x64.gz", "gz", gzipped("tree-sitter"))
	if err != nil || !reflect.DeepEqual(nodes, []Node{{Path: "tree-sitter-linux-x64", Mode: 0o555,
		Digest: digestOf([]byte("tree-sitter"))}}) || string(files["tree-sitter-linux-x64"]) != "tree-sitter" {
		t.Errorf("Unpack of a gzipped file = %v, %q, %v; want the file, without .gz, runnable", nodes, files, err)
	}
	if _, _, err := Unpack("a.rar", "rar", nil); err == nil ||
		err.Error() != `a.rar is packed as "rar", and kit reads raw, gz, tgz, tar.gz, tar.xz, and zip alone` {
		t.Errorf("Unpack of a format kit does not read gave %v", err)
	}
	for _, format := range []string{"gz", "tgz", "tar.xz", "zip"} {
		if _, _, err := Unpack("a."+format, format, []byte("broken")); err == nil || !strings.HasPrefix(err.Error(), "a."+format+": ") {
			t.Errorf("Unpack of a broken %s gave %v", format, err)
		}
	}
	broken := pack(t, "tgz", aTree...)
	if _, _, err := Unpack("a.tgz", "tgz", broken[:len(broken)/2]); err == nil || !strings.HasPrefix(err.Error(), "a.tgz: ") {
		t.Errorf("Unpack of a tgz cut short gave %v", err)
	}
	if _, _, err := Unpack("a.tgz", "tgz", pack(t, "tgz", packed{name: "d/", flag: tar.TypeDir})); err == nil ||
		err.Error() != "a.tgz holds no file" {
		t.Errorf("Unpack of an archive of folders alone gave %v", err)
	}
}

func TestUnpackRefusesALinkThatLeavesTheTree(t *testing.T) {
	for _, c := range []struct {
		entries []packed
		said    string
	}{
		{[]packed{{name: "bin/x", link: "../../x"}}, "a.%s holds bin/x, a link to ../../x, which leads out of the tree"},
		{[]packed{{name: "bin/x", link: "/etc/passwd"}}, "a.%s holds bin/x, a link to /etc/passwd, which leads out of the tree"},
		// up leads to the tree's top, which is inside it; up/.. leads above it, as the system follows up first.
		{[]packed{{name: "d/up", link: ".."}, {name: "x", link: "d/up/.."}}, "a.%s holds x, a link to d/up/.., which leads out of the tree"},
		{[]packed{{name: "a", link: "b"}, {name: "b", link: "a"}}, "a.%s holds a, a link to b, which leads through more than 40 links"},
		{[]packed{{name: "/etc/passwd", mode: 0o644, body: "x"}}, "a.%s holds /etc/passwd, whose path leads out of the tree"},
		{[]packed{{name: "../x", mode: 0o644, body: "x"}}, "a.%s holds ../x, whose path leads out of the tree"},
		{[]packed{{name: "d", link: "e"}, {name: "d/x", mode: 0o644, body: "x"}}, "a.%s holds d/x, whose path goes through d, a link"},
		{[]packed{{name: "d", mode: 0o644, body: "x"}, {name: "d/x", mode: 0o644, body: "x"}}, "a.%s holds d/x, whose path goes through d, a file"},
		{[]packed{{name: "x", mode: 0o644, body: "a"}, {name: "./x", mode: 0o644, body: "b"}}, "a.%s holds x twice"},
		{[]packed{{name: "x", link: ""}, {name: "y", flag: tar.TypeSymlink}}, "a.%s holds y, a link that leads nowhere"},
		{[]packed{{name: "a\nb", mode: 0o644, body: "x"}}, "a.%s holds \"a\\nb\", a name kit cannot write in a tree's digest"},
		{[]packed{{name: "a -> b", mode: 0o644, body: "x"}}, "a.%s holds \"a -> b\", a name kit cannot write in a tree's digest"},
		{[]packed{{name: "a", link: "b -> c"}}, "a.%s holds a, a link to \"b -> c\", a name kit cannot write in a tree's digest"},
		{[]packed{{name: "../y", link: "x"}}, "a.%s holds ../y, whose path leads out of the tree"},
	} {
		for _, format := range []string{"tgz", "zip"} {
			if format == "zip" && c.entries[len(c.entries)-1].flag != 0 {
				continue // a zip has no link without a target
			}
			want := strings.Replace(c.said, "%s", format, 1)
			if _, _, err := Unpack("a."+format, format, pack(t, format, c.entries...)); err == nil || err.Error() != want {
				t.Errorf("Unpack of %v as a %s gave %v; want %q", c.entries, format, err, want)
			}
		}
	}
	for flag, said := range map[byte]string{tar.TypeLink: "a.tgz holds d/p, a hard link: kit takes files and links alone",
		tar.TypeFifo: "a.tgz holds d/p, a special file: kit takes files and links alone"} {
		if _, _, err := Unpack("a.tgz", "tgz", pack(t, "tgz", packed{name: "d/p", flag: flag, link: "d/q"})); err == nil || err.Error() != said {
			t.Errorf("Unpack of a tar's entry of kind %q gave %v; want %q", flag, err, said)
		}
	}
	if _, _, err := Unpack("a.zip", "zip", pack(t, "zip", packed{name: "d/p", flag: tar.TypeFifo})); err == nil ||
		err.Error() != "a.zip holds d/p, a special file: kit takes files and links alone" {
		t.Errorf("Unpack of a zip's special file gave %v", err)
	}
	long := strings.Repeat("a/", 2049)
	if _, _, err := Unpack("a.zip", "zip", pack(t, "zip", packed{name: "p", mode: 0o755, body: "x"}, packed{name: "l", link: long})); err == nil ||
		err.Error() != "a.zip holds l, a link to more than 4096 bytes, more than kit takes" {
		t.Errorf("Unpack of a zip's link past the limit gave %v", err)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	raw, _ := w.CreateRaw(&zip.FileHeader{Name: "d/p", Method: 99})
	raw.Write([]byte("x"))
	w.Close()
	if _, _, err := Unpack("a.zip", "zip", b.Bytes()); err == nil || !strings.HasPrefix(err.Error(), "a.zip: ") {
		t.Errorf("Unpack of a zip compressed in a way Go does not read gave %v", err)
	}
}

func TestUnpackRefusesNamesAFileSystemTakesForOne(t *testing.T) {
	// macOS's file system does not tell case apart, nor two spellings of one letter in Unicode: B is the folder b
	// there, so a link to B/.. leads above the tree where b is a link to the tree's top.
	for _, c := range []struct {
		entries []packed
		said    string
	}{
		{[]packed{{name: "b", link: "."}, {name: "s", link: "B/.."}}, "a.tgz holds s, a link to B/.., which names b as B, where case is not told apart"},
		{[]packed{{name: "b", link: "."}, {name: "s", link: "B/B/../.."}}, "a.tgz holds s, a link to B/B/../.., which names b as B, where case is not told apart"},
		{[]packed{{name: "s", link: "x"}, {name: "S/t", link: "y"}}, "a.tgz holds S/t, whose path goes through S, a link"},
		// APFS takes U+13A0 and U+AB70 for one name, and Unicode's case folding does not: no folding of kit's can
		// stand for every file system's, so a link is ASCII alone.
		{[]packed{{name: "bin/tool", mode: 0o755, body: "x"}, {name: "\u13a0", link: "."}, {name: "up", link: "\uab70/\uab70/../.."}},
			"a.tgz holds \u13a0, a link to .: kit takes a link only where its name and where it leads are ASCII, " +
				"which every file system folds alike"},
		{[]packed{{name: "bin/tool", mode: 0o755, body: "x"}, {name: "up", link: "\uab70/.."}},
			"a.tgz holds up, a link to \uab70/..: kit takes a link only where its name and where it leads are ASCII, " +
				"which every file system folds alike"},
		{[]packed{{name: "A", mode: 0o644, body: "x"}, {name: "a", mode: 0o644, body: "y"}},
			"a.tgz holds A and a, one name where case is not told apart"},
		{[]packed{{name: "D/x", mode: 0o644, body: "x"}, {name: "d/y", mode: 0o644, body: "y"}},
			"a.tgz holds D and d, one name where case is not told apart"},
		{[]packed{{name: "caf\u00e9", mode: 0o644, body: "x"}, {name: "cafe\u0301", mode: 0o644, body: "y"}},
			"a.tgz holds cafe\u0301 and caf\u00e9, one name where case is not told apart"},
	} {
		if _, _, err := Unpack("a.tgz", "tgz", pack(t, "tgz", c.entries...)); err == nil || err.Error() != c.said {
			t.Errorf("Unpack of %v gave %v; want %q", c.entries, err, c.said)
		}
	}
	// A tree that tells nothing apart by case alone is taken, a link to a file spelt in another case too, as no
	// system goes through a file.
	if _, _, err := Unpack("a.tgz", "tgz", pack(t, "tgz", packed{name: "Bin/p", mode: 0o755, body: "p"},
		packed{name: "lib", link: "BIN/p"}, packed{name: "README", mode: 0o644, body: "r"}, packed{name: "readme.d/x", link: "../README"})); err != nil {
		t.Errorf("Unpack of a tree that tells nothing apart by case alone gave %v", err)
	}
}

func TestUnpackTakesTheGlobalHeaderGitArchiveWrites(t *testing.T) {
	nodes, _, err := Unpack("src.tar.gz", "tar.gz", pack(t, "tgz", packed{name: "pax_global_header", flag: tar.TypeXGlobalHeader},
		packed{name: "repo-1.0/x", mode: 0o755, body: "x"}))
	if err != nil || len(nodes) != 1 || nodes[0].Path != "repo-1.0/x" {
		t.Errorf("Unpack of git archive's tar = %v, %v; want its file alone", nodes, err)
	}
}

func TestUnpackKeepsALinkInsideTheTree(t *testing.T) {
	node := []packed{
		{name: "node-v24/bin/node", mode: 0o755, body: "node"},
		{name: "node-v24/bin/npm", link: "../lib/node_modules/npm/bin/npm-cli.js"},
		{name: "node-v24/lib/node_modules/npm/bin/npm-cli.js", mode: 0o755, body: "npm"},
		{name: "node-v24/lib64", link: "lib"},
		{name: "node-v24/npx", link: "lib64/node_modules/npm/bin/npm-cli.js"},
		{name: "node-v24/README.md", mode: 0o644, body: "read me"},
	}
	nodes, files, err := Unpack("node.tar.xz", "tar.xz", pack(t, "tar.xz", node...))
	if err != nil || len(nodes) != 6 || nodes[2] != (Node{Path: "node-v24/bin/npm", Mode: fs.ModeSymlink,
		Link: "../lib/node_modules/npm/bin/npm-cli.js"}) {
		t.Fatalf("Unpack = %v, %v; want npm kept as a link", nodes, err)
	}
	for at, want := range map[string]string{"node-v24/bin/npm": "npm", "node-v24/npx": "npm", "node-v24/bin/node": "node",
		"node-v24/./bin//node": "node"} {
		if got, err := programIn("node.tar.xz", nodes, files, at); err != nil || string(got) != want {
			t.Errorf("programIn(%s) = %q, %v; want the file the links lead to", at, got, err)
		}
	}
	for at, said := range map[string]string{
		"node-v24/bin/none":  "node.tar.xz holds no node-v24/bin/none",
		"node-v24/README.md": "node.tar.xz holds node-v24/README.md, which may not be run: kit takes a program whose mode lets it run",
		"node-v24/bin":       "node.tar.xz holds node-v24/bin as a folder, and not as a file: kit takes a program that is a file",
		"node-v24/lib64":     "node.tar.xz holds node-v24/lib64 as a folder, and not as a file: kit takes a program that is a file",
		"../x":               "node.tar.xz holds no program at ../x, which leads out of the tree",
	} {
		if _, err := programIn("node.tar.xz", nodes, files, at); err == nil || err.Error() != said {
			t.Errorf("programIn(%s) gave %v; want %q", at, err, said)
		}
	}
}

func TestUnpackRefusesMoreThanKitTakes(t *testing.T) {
	was := programLimit
	programLimit = 3
	if _, _, err := Unpack("a.tgz", "tgz", pack(t, "tgz", packed{name: "p", mode: 0o755, body: "four"})); err == nil ||
		err.Error() != "a.tgz holds p of more than 3 bytes, more than kit takes" {
		t.Errorf("Unpack of a file past the limit gave %v", err)
	}
	if _, _, err := Unpack("a.gz", "gz", gzipped("four")); err == nil ||
		err.Error() != "a.gz holds a of more than 3 bytes, more than kit takes" {
		t.Errorf("Unpack of a gzipped file past the limit gave %v", err)
	}
	programLimit = was
	was = treeLimit
	treeLimit = 5
	defer func() { treeLimit = was }()
	if _, _, err := Unpack("a.zip", "zip", pack(t, "zip", packed{name: "p", mode: 0o755, body: "four"},
		packed{name: "q", mode: 0o755, body: "four"})); err == nil || err.Error() != "a.zip holds more than 5 bytes in all, more than kit takes" {
		t.Errorf("Unpack of a tree past the limit gave %v", err)
	}
	// Bytes that do not compress, so that cutting the archive's end cuts a file.
	var noise strings.Builder
	for i := 0; i < 200; i++ {
		noise.WriteString(sha([]byte{byte(i)}))
	}
	treeLimit = was
	cut := pack(t, "tgz", packed{name: "p", mode: 0o755, body: noise.String()})
	if _, _, err := Unpack("a.tgz", "tgz", cut[:len(cut)-2000]); err == nil || !strings.HasPrefix(err.Error(), "a.tgz: p: ") {
		t.Errorf("Unpack of a tgz cut off inside a file gave %v", err)
	}
}

func TestTreeDigestIsTheSameForTheSameTree(t *testing.T) {
	nodes, _, _ := Unpack("a.tgz", "tgz", pack(t, "tgz", aTree...))
	reversed := []Node{nodes[2], nodes[1], nodes[0]}
	text := "file 0444 " + hexOf(digestOf([]byte("read me"))) + " d/README\n" +
		"link d/bin/prog -> ../prog\n" +
		"file 0555 " + hexOf(digestOf([]byte("program"))) + " d/prog\n"
	if got := TreeDigest(nodes); got != digestOf([]byte(text)) || TreeDigest(reversed) != got {
		t.Errorf("TreeDigest = %s; want the digest of\n%s, whatever the order", got, text)
	}
	zipped, _, _ := Unpack("a.zip", "zip", pack(t, "zip", aTree...))
	if TreeDigest(zipped) != TreeDigest(nodes) {
		t.Error("one tree, packed as a tgz and as a zip, has two digests")
	}
}

func TestTreeDigestChangesWithAMode(t *testing.T) {
	runnable := []Node{{Path: "p", Mode: 0o555, Digest: digestOf([]byte("x"))}}
	readable := []Node{{Path: "p", Mode: 0o444, Digest: digestOf([]byte("x"))}}
	linked := []Node{{Path: "p", Mode: fs.ModeSymlink, Link: "x"}}
	if TreeDigest(runnable) == TreeDigest(readable) || TreeDigest(runnable) == TreeDigest(linked) {
		t.Error("TreeDigest is the same for a file runnable, a file that is not, and a link")
	}
}
