// claude-sandbox-statusline shows how this sandbox was launched in Claude Code's status line.
//
// The launcher's own notes (--git-ro forwarding a netrc, the agent withheld, ...) go to stderr and
// scroll away the moment the TUI starts, so nothing on screen says what the session can reach. The
// launcher puts a summary in $CLAUDE_SANDBOX_FLAGS — space-separated tags, worked out from what
// was actually forwarded rather than from the flags typed — and points the status line here with
// `claude --settings`, which leaves the host's settings.json alone.
//
// --settings outranks every settings file, so it also hides a statusLine you set yourself. That
// one is looked up and run with the same input, and its output goes after ours, so it keeps
// working.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// render is the sandbox's part of the line.
func render(flags string) string {
	var b strings.Builder
	b.WriteString("\033[2msandbox\033[0m")
	for _, tag := range strings.Fields(flags) {
		color := "2"
		switch {
		case tag == "git", strings.HasPrefix(tag, "identities"), tag == "yolo":
			color = "1;33" // can push / skips permission prompts
		case tag == "containers":
			color = "33" // seccomp and AppArmor lifted
		}
		if strings.HasPrefix(tag, "city:") {
			tag = strings.ReplaceAll(tag, "_", " ")
		}
		fmt.Fprintf(&b, " \033[%sm%s\033[0m", color, tag)
	}
	return b.String()
}

// userCommand is the statusLine of the sandbox's user-level settings, if it is not this one. A
// statusLine from the project's own .claude/ is a command out of the repo, and running it here
// would skip Claude Code's trust prompt for that folder, so it is never looked at.
func userCommand(settings []byte) string {
	var s struct {
		StatusLine struct {
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	if json.Unmarshal(settings, &s) != nil || strings.Contains(s.StatusLine.Command, "claude-sandbox-statusline") {
		return ""
	}
	return s.StatusLine.Command
}

func main() {
	input, _ := io.ReadAll(os.Stdin)
	out := render(os.Getenv("CLAUDE_SANDBOX_FLAGS"))
	if settings, err := os.ReadFile(os.Getenv("HOME") + "/.claude/settings.json"); err == nil {
		if cmd := userCommand(settings); cmd != "" {
			c := exec.Command("sh", "-c", cmd)
			c.Stdin = bytes.NewReader(bytes.TrimRight(input, "\n")) // as $(cat) hands it on
			userOut, _ := c.Output()
			if s := strings.TrimRight(string(userOut), "\n"); s != "" {
				out += " \033[2m│\033[0m " + s
			}
		}
	}
	fmt.Println(out)
}
