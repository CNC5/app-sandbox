package main

import (
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	netrc := `machine other.example login o password op
machine forge.corp login bare-user
  password bare-pass
macdef init
  machine forge.corp:3000 login evil password evil

machine forge.corp:3000 login port-user password port-pass
machine forge.corp login second password second
machine nopass.example login np account password
default login def password defpass
`
	for host, want := range map[string][2]string{
		"forge.corp:3000": {"port-user", "port-pass"},
		"forge.corp":      {"bare-user", "bare-pass"},
		"forge.corp:4000": {"bare-user", "bare-pass"},
		"unknown.example": {"def", "defpass"},
		"nopass.example":  {"def", "defpass"},
		"other.example":   {"o", "op"},
	} {
		l, p := lookup(netrc, host)
		if l != want[0] || p != want[1] {
			t.Errorf("lookup(%s) = %q %q, want %q", host, l, p, want)
		}
	}
	if l, p := lookup("machine a password x\n", "a"); l != "" || p != "x" {
		t.Errorf("no login: %q %q", l, p)
	}
	if _, p := lookup("machine a login b\n", "c"); p != "" {
		t.Errorf("no match: %q", p)
	}
}

func TestReadRequest(t *testing.T) {
	q := readRequest(strings.NewReader("protocol=https\nhost=h:1\nusername=u\n\nhost=ignored\n"))
	if q != (request{"h:1", "https", "u"}) {
		t.Errorf("readRequest = %+v", q)
	}
}
