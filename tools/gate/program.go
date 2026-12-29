package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// program judges a program kit fetched: its sha256 is the one kit.lock names, for the pin given and the program of
// that name, on this machine's platform. kit keeps a program in its cache by its name, so the name is the file's. It
// gives 0 when it is, 1 when it is not, and 2 when it cannot judge.
func program(options map[string]string, stdout io.Writer) int {
	path, pin, lockPath := options["--program"], options["--pin"], options["--lock"]
	if len(options) != 3 || path == "" || pin == "" || lockPath == "" {
		fmt.Fprintln(stdout, "usage: gate --program=<path> --pin=<source:id> --lock=<kit.lock>")
		return 2
	}
	cannot := func(err error) int {
		fmt.Fprintf(stdout, "gate: %s: %v\n", pin, err)
		return 2
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return cannot(err)
	}
	text, err := os.ReadFile(lockPath)
	if err != nil {
		return cannot(err)
	}
	var lock struct {
		Pins map[string]struct {
			Files map[string]struct {
				Programs map[string]struct {
					Digest string `json:"digest"`
				} `json:"programs"`
			} `json:"files"`
		} `json:"pins"`
	}
	if err := json.Unmarshal(text, &lock); err != nil {
		return cannot(fmt.Errorf("kit.lock: %w", err))
	}
	platform, name := runtime.GOOS+"/"+runtime.GOARCH, filepath.Base(path)
	want := lock.Pins[pin].Files[platform].Programs[name].Digest
	if want == "" {
		return cannot(fmt.Errorf("kit.lock holds no program %s of %s for %s", name, pin, platform))
	}
	sum := sha256.Sum256(body)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != want {
		fmt.Fprintf(stdout, "gate: %s: refused: %s has the digest %s, and kit.lock names %s\n", pin, path, got, want)
		return 1
	}
	fmt.Fprintf(stdout, "gate: %s: ok: %s is the program %s kit.lock names\n", pin, path, name)
	return 0
}
