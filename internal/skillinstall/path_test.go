package skillinstall

import (
	"path/filepath"
	"testing"

	"github.com/arasovic/pi-worker/internal/config"
)

// The npm installer writes the receipt to the same place.
func TestUserReceiptPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	userDir, err := config.UserDir()
	if err != nil {
		t.Fatalf("config.UserDir() error = %v", err)
	}

	got, err := UserReceiptPath()
	want := filepath.Join(userDir, "skill-install.json")
	if err != nil || got != want || filepath.Base(userDir) != "pi-worker" {
		t.Fatalf("UserReceiptPath() = %q, %v, want %q in a pi-worker directory", got, err, want)
	}
}
