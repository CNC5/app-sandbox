package launcher

import "testing"

func TestSplitMountSpec(t *testing.T) {
	for in, want := range map[string][2]string{
		"~/notes:docs": {"~/notes", "docs"},
		"/abs/path":    {"/abs/path", ""},
		"/a:b/c":       {"/a:b/c", ""},
		"dir:":         {"dir:", ""},
		":name":        {":name", ""},
		"/a:b:c":       {"/a:b", "c"},
	} {
		p, n := splitMountSpec(in)
		if p != want[0] || n != want[1] {
			t.Errorf("splitMountSpec(%q) = %q %q", in, p, n)
		}
	}
}
