// Package assets holds the repo's apps/ directory, embedded at build time, so the binary runs from
// anywhere. AppDir unpacks it to disk for docker build and for the files an app mounts.
//
// apps.tar is made by `make build`: go:embed skips a directory holding its own go.mod, which
// would drop apps/claude-code/helpers, so the tree is embedded as one archive instead.
package assets

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed apps.tar
var appsTar []byte

const unpackPrefix = ".unpack-"

// AppDir returns apps/<name> unpacked under root/apps/<version>, where the version is a hash of
// the embedded tree: a rebuilt binary unpacks afresh, and older versions are removed.
func AppDir(root, name string) (string, error) {
	sum := sha256.Sum256(appsTar)
	base := filepath.Join(root, "apps")
	dir := filepath.Join(base, hex.EncodeToString(sum[:8]))
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := unpack(base, dir); err != nil {
			return "", fmt.Errorf("unpacking the apps to %s: %w", base, err)
		}
		prune(base, filepath.Base(dir))
	} else if err != nil {
		return "", err
	}
	app := filepath.Join(dir, name)
	if fi, err := os.Stat(app); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("no apps/%s in this build", name)
	}
	return app, nil
}

// unpack extracts appsTar into a temporary directory and renames it to dir, so a concurrent run
// never sees a half-written tree.
func unpack(base, dir string) error {
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(base, unpackPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	tr := tar.NewReader(bytes.NewReader(appsTar))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rel := path.Clean(h.Name)
		if rel == "." {
			continue
		}
		if !fs.ValidPath(rel) {
			return fmt.Errorf("bad path in archive: %s", h.Name)
		}
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		mode := fs.FileMode(h.Mode).Perm()
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, mode|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeFile(dst, tr, mode); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported entry in archive: %s", h.Name)
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		if _, serr := os.Stat(dir); serr == nil {
			return nil // another run got there first
		}
		return err
	}
	return nil
}

func writeFile(dst string, r io.Reader, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// prune removes the versions other than keep. A running container is unaffected: docker read the
// seccomp profile at start, and a bind mount holds on to its file.
func prune(base, keep string) {
	ents, _ := os.ReadDir(base)
	for _, e := range ents {
		if e.Name() != keep && !strings.HasPrefix(e.Name(), unpackPrefix) {
			os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}
