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
	"strings"
)

// The most kit takes, in bytes: a file of a release, a program inside one, and a release's file of checksums. Tests
// make them smaller.
var (
	fileLimit     int64 = 1 << 30
	programLimit  int64 = 1 << 30
	checksumLimit int64 = 16 << 20
)

// extract gives the bytes of the program at a path inside an archive. kit reads .tar.gz and .zip, which Go's own
// library opens, and nothing else. The program is a file of its own in the archive: a link, or anything else that is
// not a file, is refused, as it holds no program's bytes.
func extract(name string, body []byte, program string) ([]byte, error) {
	switch {
	case strings.HasSuffix(name, ".tar.gz"):
		z, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		r := tar.NewReader(z)
		for {
			header, err := r.Next()
			switch {
			case errors.Is(err, io.EOF):
				return nil, fmt.Errorf("%s holds no %s", name, program)
			case err != nil:
				return nil, fmt.Errorf("%s: %w", name, err)
			case strings.TrimPrefix(header.Name, "./") == program:
				return take(name, program, tarKind(header), r)
			}
		}
	case strings.HasSuffix(name, ".zip"):
		r, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, f := range r.File {
			if f.Name == program {
				opened, err := f.Open()
				if err != nil {
					return nil, fmt.Errorf("%s: %w", name, err)
				}
				return take(name, program, zipKind(f.Mode()), opened)
			}
		}
		return nil, fmt.Errorf("%s holds no %s", name, program)
	}
	return nil, fmt.Errorf("kit reads .tar.gz and .zip archives alone, and %s is neither", name)
}

// take reads the program out of an archive, where it is a file, and no larger than kit takes. what names what the
// entry is where it is not a file, or is "".
func take(name, program, what string, r io.Reader) ([]byte, error) {
	if what != "" {
		return nil, fmt.Errorf("%s holds %s as %s, and not as a file: kit takes a program that is a file",
			name, program, what)
	}
	body, err := io.ReadAll(io.LimitReader(r, programLimit+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("%s: %s: %w", name, program, err)
	case int64(len(body)) > programLimit:
		return nil, fmt.Errorf("%s holds %s of more than %d bytes, more than kit takes", name, program, programLimit)
	}
	return body, nil
}

// tarKind names what a tar's entry is, where it is not a file. A hard link is an entry of its own, which holds no
// bytes.
func tarKind(h *tar.Header) string {
	switch h.Typeflag {
	case tar.TypeReg:
		return ""
	case tar.TypeSymlink:
		return "a link"
	case tar.TypeLink:
		return "a hard link"
	case tar.TypeDir:
		return "a directory"
	}
	return "a special file"
}

// zipKind names what a zip's entry is, where it is not a file.
func zipKind(mode fs.FileMode) string {
	switch {
	case mode.IsRegular():
		return ""
	case mode&fs.ModeSymlink != 0:
		return "a link"
	case mode.IsDir():
		return "a directory"
	}
	return "a special file"
}
