package assets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppDir(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "apps", "0000000000000000")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := AppDir(root, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	// helpers/ has its own go.mod, which plain go:embed would have skipped.
	for _, f := range []string{"Dockerfile", ".dockerignore", "helpers/go.mod"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, err := os.Stat(stale); err == nil {
		t.Errorf("stale version %s was not pruned", stale)
	}
	again, err := AppDir(root, "claude-code")
	if err != nil || again != dir {
		t.Errorf("second AppDir = %q, %v; want %q", again, err, dir)
	}
	if _, err := AppDir(root, "nope"); err == nil {
		t.Error("AppDir of a missing app succeeded")
	}
}
