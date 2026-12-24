package os

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	goos "os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// Files is the machine's own files.
type Files struct{}

func (Files) Read(path string) ([]byte, error) { return goos.ReadFile(path) }

func (Files) Write(path string, data []byte, perm fs.FileMode) error {
	if err := goos.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return goos.WriteFile(path, data, perm)
}

func (Files) Link(target, path string) error {
	if err := goos.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return goos.Symlink(target, path)
}

func (Files) ReadLink(path string) (string, error)  { return goos.Readlink(path) }
func (Files) Remove(path string) error              { return goos.Remove(path) }
func (Files) Stat(path string) (fs.FileInfo, error) { return goos.Lstat(path) }
func (Files) Rename(from, to string) error          { return goos.Rename(from, to) }

func (Files) List(dir string) ([]string, error) {
	entries, err := goos.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names, err
}

// Clock is the machine's clock.
type Clock struct{}

func (Clock) Now() time.Time { return time.Now() }

// Processes runs the machine's programs.
type Processes struct{}

// Run runs a program to its end. A program that cannot be found is an error, and status -1, before anything starts.
func (Processes) Run(ctx context.Context, c ports.Cmd) (int, error) {
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Env, cmd.Dir = c.Env, c.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, c.Stdout, c.Stderr
	return exit(cmd.Run())
}

// exit gives the status of a program that ran, whatever it was, or -1 and the error of one that did not.
func exit(err error) (int, error) {
	var ended interface{ ExitCode() int }
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ended):
		return ended.ExitCode(), nil
	}
	return -1, err
}

// Replace runs a program in kit's place. It returns only where the program cannot be run.
func (Processes) Replace(c ports.Cmd) error {
	env := c.Env
	if env == nil {
		env = goos.Environ()
	}
	path := c.Path
	if !strings.Contains(path, "/") {
		found, err := lookPath(path, env)
		if err != nil {
			return err
		}
		path = found
	}
	return syscall.Exec(path, append([]string{c.Path}, c.Args...), env)
}

// lookPath finds a program by its name on the PATH an environment holds.
func lookPath(name string, env []string) (string, error) {
	for _, kv := range env {
		if dirs, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(dirs) {
				path := filepath.Join(dir, name)
				if info, err := goos.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
					return path, nil
				}
			}
		}
	}
	return "", fmt.Errorf("there is no %s on the PATH", name)
}

// Machine is the machine kit runs on. Its home gives the home of the person's account, nil for the system's own
// user database's.
type Machine struct {
	home func() (string, error)
}

// home gives the home of the person's account, as the system's user database gives it for the user that runs kit.
func home() (string, error) { return homeOf(user.LookupId(strconv.Itoa(goos.Getuid()))) }

// homeOf gives an account's home, as the user database looked it up.
func homeOf(u *user.User, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func (Machine) Platform() string { return runtime.GOOS + "/" + runtime.GOARCH }

// Cache is the person's cache, as the system names it, with kit's folder in it.
func (Machine) Cache() (string, error) {
	dir, err := goos.UserCacheDir()
	return dir + "/kit", err
}

// State is where kit keeps what is the person's, such as what they trust: .local/state/kit in the home of their
// account, as the system's user database gives it. No environment variable moves it, so whoever sets kit's
// environment cannot point kit at a store of trust of their own making.
func (m Machine) State() (string, error) {
	lookup := m.home
	if lookup == nil {
		lookup = home
	}
	dir, err := lookup()
	switch {
	case err != nil:
		return "", fmt.Errorf("kit cannot find your account's home in the system's user database: %w", err)
	case dir == "":
		return "", errors.New("kit cannot find your account's home: the system's user database gives none")
	}
	return dir + "/.local/state/kit", nil
}

// Executable gives the path of the kit that runs, with no link in it.
func (Machine) Executable() (string, error) {
	path, err := goos.Executable()
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	return path, err
}

func (Machine) Environ() []string { return goos.Environ() }
func (Machine) Args() []string    { return goos.Args }
