package launcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"app-sandbox/internal/docker"
)

// UserName is the container user's name, whatever its uid. The image's /etc/subuid grants its
// range by this name, so it is fixed.
const UserName = "sandbox"

// The images carry no user of their own: they are built once for every caller. The container
// user's passwd and group entries come from here instead — the image's own files plus one line for
// the caller's ids, mounted read-only over /etc/passwd and /etc/group.
//
// They are rewritten on every run, in the host's runtime dir rather than under ~: with --containers
// setuid su and newuidmap read /etc/passwd, so a file a sandbox could reach (through -m ~, say) and
// edit for the next run would be a way to root in that one.

// mountUser mounts the generated passwd and group files into r.
func (c *Core) mountUser(d *docker.Docker, r *Run) error {
	passwd, group, err := basePasswd(d, c.Image)
	if err != nil {
		return err
	}
	passwd, group = userFiles(passwd, group, c.HostUID, c.HostGID)
	dir := userFilesDir(c.App)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"passwd": passwd, "group": group} {
		path := filepath.Join(dir, name)
		if err := writeReplace(path, data); err != nil {
			return err
		}
		r.Mount(path + ":/etc/" + name + ":ro")
	}
	return nil
}

// userFilesDir is where the generated files go: $XDG_RUNTIME_DIR, else the cache dir.
func userFilesDir(app string) string {
	root := filepath.Join(CacheDir(), "run")
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			root = filepath.Join(d, "app-sandbox")
		}
	}
	return filepath.Join(root, "etc", app)
}

// writeReplace writes data to a new file renamed over path, so a container still running on the
// old file keeps it, and a new one never sees a half-written one.
func writeReplace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// basePasswd is the image's own /etc/passwd and /etc/group, read once per image build and cached
// by image id.
func basePasswd(d *docker.Docker, image string) (passwd, group []byte, err error) {
	id, err := d.ImageID(image)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot inspect image %s: %w", image, err)
	}
	dir := filepath.Join(CacheDir(), "etc", strings.TrimPrefix(id, "sha256:"))
	passwd, err1 := os.ReadFile(filepath.Join(dir, "passwd"))
	group, err2 := os.ReadFile(filepath.Join(dir, "group"))
	if err1 == nil && err2 == nil {
		return passwd, group, nil
	}
	read := func(name string) ([]byte, error) {
		out, err := d.Output("run", "--rm", "--network", "none", "--cap-drop", "ALL",
			"--security-opt", "no-new-privileges", "--user", "65534:65534", "--entrypoint", "cat",
			image, "/etc/"+name)
		if err != nil {
			return nil, fmt.Errorf("cannot read /etc/%s from image %s: %w", name, image, err)
		}
		return []byte(out + "\n"), nil
	}
	if passwd, err = read("passwd"); err != nil {
		return nil, nil, err
	}
	if group, err = read("group"); err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err == nil {
		writeReplace(filepath.Join(dir, "passwd"), passwd) // only a cache: a failure costs a rerun
		writeReplace(filepath.Join(dir, "group"), group)
	}
	return passwd, group, nil
}

// userFiles adds the container user to the image's passwd and group: UserName at uid:gid, with
// home ContainerHome. An entry already holding that name or uid gives way to it. A group already
// holding gid is kept as the user's primary group, as useradd would. uid 0 is root already, and
// the files are returned unchanged.
func userFiles(passwd, group []byte, uid, gid int) ([]byte, []byte) {
	if uid == 0 {
		return passwd, group
	}
	u, g := strconv.Itoa(uid), strconv.Itoa(gid)
	var p bytes.Buffer
	for _, f := range entries(passwd) {
		if f[0] == UserName || (len(f) > 2 && f[2] == u) {
			continue
		}
		p.WriteString(strings.Join(f, ":") + "\n")
	}
	fmt.Fprintf(&p, "%s:x:%s:%s:%s:%s:/bin/bash\n", UserName, u, g, UserName, ContainerHome)

	groups := entries(group)
	for _, f := range groups {
		if len(f) > 2 && f[2] == g {
			return p.Bytes(), group
		}
	}
	var gr bytes.Buffer
	for _, f := range groups {
		if f[0] != UserName {
			gr.WriteString(strings.Join(f, ":") + "\n")
		}
	}
	fmt.Fprintf(&gr, "%s:x:%s:\n", UserName, g)
	return p.Bytes(), gr.Bytes()
}

// entries splits an /etc/passwd-style file into its non-empty lines' fields.
func entries(data []byte) [][]string {
	var out [][]string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" {
			out = append(out, strings.Split(l, ":"))
		}
	}
	return out
}
