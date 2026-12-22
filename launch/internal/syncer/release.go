package syncer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// refusedError is a release that built but may not be deployed.
type refusedError struct{ reason string }

func (e *refusedError) Error() string { return "release refused: " + e.reason }

func refused(format string, a ...any) error { return &refusedError{fmt.Sprintf(format, a...)} }

// checkRelease refuses a tree that could reach outside itself once it's
// deployed (D100). Caddy serves static releases and follows symlinks, so a
// link to its own data would publish its TLS keys. Allowed are directories,
// regular files, and symlinks that stay inside dir however many links they
// go through; absolute links are refused even when they point inside, since
// a release moves after it's built. dir itself must be a real directory: a
// build can replace the one it was given.
//
// Nothing may be able to write to dir meanwhile: the build unit has ended,
// or root made the tree.
func checkRelease(dir string) error {
	if info, err := os.Lstat(dir); err != nil {
		return err
	} else if !info.IsDir() {
		return refused("the build replaced its source directory with something else")
	}
	// os.Root resolves links one step at a time and fails at the first
	// that would leave dir.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		switch d.Type() {
		case 0, fs.ModeDir:
			return nil
		case fs.ModeSymlink:
			// A dangling link is harmless: the release is read-only once
			// deployed, so its target can't appear later.
			if _, err := root.Stat(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return refused("symlink %q doesn't resolve inside the release", rel)
			}
			return nil
		default:
			return refused("%q is a special file (a pipe, socket or device)", rel)
		}
	})
}
