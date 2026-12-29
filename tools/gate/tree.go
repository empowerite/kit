package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// tree judges the tree of a tool kit fetched: its digest, taken by the rule kit.lock's is, is the one kit.lock names
// for the pin given, on this machine's platform. The judge walks the folder itself, so the gate does not take kit's
// word that a tool is the one pinned. It gives 0 when it is, 1 when it is not, and 2 when it cannot judge.
func tree(options map[string]string, stdout io.Writer) int {
	dir, pin, lockPath := options["--tree"], options["--pin"], options["--lock"]
	if len(options) != 3 || dir == "" || pin == "" || lockPath == "" {
		fmt.Fprintln(stdout, "usage: gate --tree=<folder> --pin=<source:id> --lock=<kit.lock>")
		return 2
	}
	cannot := func(err error) int {
		fmt.Fprintf(stdout, "gate: %s: %v\n", pin, err)
		return 2
	}
	text, err := os.ReadFile(lockPath)
	if err != nil {
		return cannot(err)
	}
	var lock struct {
		Pins map[string]struct {
			Files map[string]struct {
				Tree string `json:"tree"`
			} `json:"files"`
		} `json:"pins"`
	}
	if err := json.Unmarshal(text, &lock); err != nil {
		return cannot(fmt.Errorf("kit.lock: %w", err))
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	want := lock.Pins[pin].Files[platform].Tree
	if want == "" {
		return cannot(fmt.Errorf("kit.lock holds no tree of %s for %s", pin, platform))
	}
	got, err := digestOf(dir)
	if err != nil {
		return cannot(err)
	}
	if got != want {
		fmt.Fprintf(stdout, "gate: %s: refused: %s has the digest %s, and kit.lock names %s\n", pin, dir, got, want)
		return 1
	}
	fmt.Fprintf(stdout, "gate: %s: ok: %s is the tree kit.lock names\n", pin, dir)
	return 0
}

// digestOf gives the digest of the tree a folder holds: one line a file or a link below it, sorted by path, a file
// as "file <its mode, as 4 octal digits> <its sha256, in hex> <path>", and a link as "link <path> -> <where it
// leads>", each line ending in a newline; the digest is the sha256 of the text, as "sha256:<hex>". A folder is no
// line of its own.
func digestOf(dir string) (string, error) {
	type line struct{ path, text string }
	var lines []line
	err := filepath.Walk(dir, func(at string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, at)
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			return nil
		}
		if !speakable(rel) {
			return fmt.Errorf("%s holds %q, a name kit's digest of a tree cannot hold", dir, rel)
		}
		text, err := lineOf(at, rel, info)
		lines = append(lines, line{rel, text})
		return err
	})
	if err != nil {
		return "", err
	}
	slices.SortFunc(lines, func(a, b line) int { return strings.Compare(a.path, b.path) })
	all := sha256.New()
	for _, l := range lines {
		io.WriteString(all, l.text)
	}
	return "sha256:" + hex.EncodeToString(all.Sum(nil)), nil
}

// speakable says whether a name can stand in a line of a tree's digest, as kit's own rule says: one that holds no
// control character, which could end the line, nor " -> ", which says where a link leads.
func speakable(name string) bool {
	control := func(r rune) bool { return r < 0x20 || r == 0x7f }
	return !strings.Contains(name, " -> ") && !strings.ContainsFunc(name, control)
}

// lineOf gives a file's or a link's line of a tree's digest, by its path in the tree.
func lineOf(at, rel string, info fs.FileInfo) (string, error) {
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(at)
		if err == nil && !speakable(target) {
			err = fmt.Errorf("%s leads to %q, a name kit's digest of a tree cannot hold", at, target)
		}
		return "link " + rel + " -> " + target + "\n", err
	case mode.IsRegular():
		body, err := os.ReadFile(at)
		sum := sha256.Sum256(body)
		return fmt.Sprintf("file %04o %s %s\n", mode.Perm(), hex.EncodeToString(sum[:]), rel), err
	}
	return "", fmt.Errorf("%s is neither a file, a link, nor a folder", at)
}
