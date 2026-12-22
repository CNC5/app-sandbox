package main

import "testing"

func TestRender(t *testing.T) {
	got := render("profile:default git city:New_York containers identities(~/.ssh/k)")
	want := "\033[2msandbox\033[0m \033[2mprofile:default\033[0m \033[1;33mgit\033[0m \033[2mcity:New York\033[0m \033[33mcontainers\033[0m \033[1;33midentities(~/.ssh/k)\033[0m"
	if got != want {
		t.Errorf("render = %q", got)
	}
	if got := render(""); got != "\033[2msandbox\033[0m" {
		t.Errorf("render empty = %q", got)
	}
}

func TestUserCommand(t *testing.T) {
	for in, want := range map[string]string{
		`{"statusLine":{"type":"command","command":"my-line"}}`:                 "my-line",
		`{"statusLine":{"command":"/usr/local/bin/claude-sandbox-statusline"}}`: "",
		`{}`:       "",
		`not json`: "",
	} {
		if got := userCommand([]byte(in)); got != want {
			t.Errorf("userCommand(%s) = %q, want %q", in, got, want)
		}
	}
}
