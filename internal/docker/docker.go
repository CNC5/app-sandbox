// Package docker is a thin wrapper around the docker CLI. The launcher shells out rather than
// talking to the Engine API so that the final `docker run` keeps the CLI's own TTY, stdin and
// signal handling.
package docker

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
)

type Docker struct {
	Path string
}

// Find locates docker in PATH.
func Find() (*Docker, error) {
	p, err := exec.LookPath("docker")
	if err != nil {
		return nil, errors.New("docker not found in PATH")
	}
	return &Docker{Path: p}, nil
}

// Command is a docker invocation with stdin, stdout and stderr passed through.
func (d *Docker) Command(args ...string) *exec.Cmd {
	c := exec.Command(d.Path, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c
}

// Output runs docker and returns its stdout with trailing newlines removed, as $(...) would.
// stderr is discarded.
func (d *Docker) Output(args ...string) (string, error) {
	out, err := exec.Command(d.Path, args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// CombinedOutput is Output with stderr folded in, as $(... 2>&1) would.
func (d *Docker) CombinedOutput(args ...string) (string, error) {
	out, err := exec.Command(d.Path, args...).CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

func (d *Docker) ImageExists(image string) bool {
	return exec.Command(d.Path, "image", "inspect", image).Run() == nil
}

// ImageID returns the image's content id (sha256:...).
func (d *Docker) ImageID(image string) (string, error) {
	return d.Output("image", "inspect", "-f", "{{.Id}}", image)
}

// ImageLabel returns the label's value, or "" when it is missing or the image cannot be inspected.
func (d *Docker) ImageLabel(image, key string) string {
	out, err := d.Output("image", "inspect", "-f", `{{index .Config.Labels "`+key+`"}}`, image)
	if err != nil {
		return ""
	}
	return out
}

type Network struct {
	Options map[string]string
	IPAM    struct {
		Config []struct {
			Subnet string
		}
	}
}

// NetworkInspect returns the network, or ok=false when docker cannot inspect it (it does not exist).
func (d *Docker) NetworkInspect(name string) (n Network, ok bool) {
	out, err := d.Output("network", "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return n, false
	}
	if err := json.Unmarshal([]byte(out), &n); err != nil {
		return n, false
	}
	return n, true
}

// Running lists the names of running containers matching every filter.
func (d *Docker) Running(filters ...string) string {
	args := []string{"ps"}
	for _, f := range filters {
		args = append(args, "--filter", f)
	}
	out, _ := d.Output(append(args, "--format", "{{.Names}}")...)
	return out
}
