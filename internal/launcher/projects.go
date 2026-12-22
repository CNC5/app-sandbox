package launcher

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"app-sandbox/internal/ids"
)

// WorkingDir is $PWD with every symlink resolved, the usual project source.
func WorkingDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(wd)
}

// MountProjects mounts the project src at /projects/<name> (name defaults to src's basename) and
// every -m DIR[:NAME] spec in extra next to it, each repo with .git/config and .git/hooks read-only.
// With src empty only the extra mounts are made. It returns the project's name and the container
// paths of the extra mounts.
func MountProjects(r *Run, src, name string, extra []string) (projectName string, extraDirs []string, err error) {
	used := map[string]string{}
	if src != "" {
		if name == "" {
			name = filepath.Base(src)
		}
		name = ids.Sanitize(name)
		used[name] = src
		r.Mount(src + ":" + ProjectRoot + "/" + name)
		if err := protectGit(r, src, ProjectRoot+"/"+name); err != nil {
			return "", nil, err
		}
	}

	for _, spec := range extra {
		path, n := splitMountSpec(spec)
		path = ExpandTilde(path)
		if _, err := os.Stat(path); err != nil {
			return "", nil, fmt.Errorf("mount source does not exist: %s", path)
		}
		if path, err = Canonical(path); err != nil {
			return "", nil, err
		}
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			return "", nil, fmt.Errorf("mount source is not a directory: %s", path)
		}
		if n == "" {
			n = filepath.Base(path)
		}
		n = ids.Sanitize(n)
		if prev, ok := used[n]; ok {
			return "", nil, fmt.Errorf("mount name '%s' is already used by %s — disambiguate with -m %s:OTHERNAME", n, prev, path)
		}
		used[n] = path
		r.Mount(path + ":" + ProjectRoot + "/" + n)
		if err := protectGit(r, path, ProjectRoot+"/"+n); err != nil {
			return "", nil, err
		}
		extraDirs = append(extraDirs, ProjectRoot+"/"+n)
	}
	return name, extraDirs, nil
}

// protectGit: a mounted repo is read-write except for .git/config and .git/hooks. Both can name
// commands, host git runs them — the launcher's own --pull and --list-instances, your push after
// review — and neither shows up in the diff you review. A file bind mount cannot be renamed over,
// so `git config` writes (git remote add, push -u) fail in here; do those on the host.
func protectGit(r *Run, src, dst string) error {
	if fi, err := os.Stat(src + "/.git"); err != nil || !fi.IsDir() {
		return nil
	}
	if fi, err := os.Stat(src + "/.git/config"); err == nil && fi.Mode().IsRegular() {
		r.Mount(src + "/.git/config:" + dst + "/.git/config:ro")
	}
	// Create it first: an absent hooks dir would be the sandbox's to create.
	if err := os.MkdirAll(src+"/.git/hooks", 0o777); err != nil {
		return err
	}
	r.Mount(src + "/.git/hooks:" + dst + "/.git/hooks:ro")
	return nil
}

// splitMountSpec splits DIR[:NAME] on the LAST colon, so absolute paths with no name still work.
func splitMountSpec(spec string) (path, name string) {
	i := strings.LastIndex(spec, ":")
	if i < 0 {
		return spec, ""
	}
	p, n := spec[:i], spec[i+1:]
	if p != "" && n != "" && !strings.Contains(n, "/") {
		return p, n
	}
	return spec, ""
}
