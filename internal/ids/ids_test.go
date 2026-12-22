package ids

import "testing"

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"myapp":      "myapp",
		"my app":     "my-app",
		"-x":         "x",
		".hidden":    "hidden",
		"":           "project",
		"..":         ".",
		"a/b:c":      "a-b-c",
		"-.x":        "x",
		"ünïcode.go": "n-code.go",
	} {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsPlausibleID(t *testing.T) {
	for in, want := range map[string]bool{
		"default": true, "fix-42": true, "a.b_c": true, ".": false, "": false,
		"-x": false, "x y": false, "a/b": false,
		"a234567890123456789012345678901234567890123456789012345678901234":  true,
		"a2345678901234567890123456789012345678901234567890123456789012345": false,
	} {
		if got := IsPlausibleID(in); got != want {
			t.Errorf("IsPlausibleID(%q) = %v, want %v", in, got, want)
		}
	}
}
