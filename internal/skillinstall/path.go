package skillinstall

import (
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/config"
)

// UserReceiptPath returns where the installer writes the receipt.
func UserReceiptPath() (string, error) {
	userDir, err := config.UserDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(userDir, "skill-install.json"), nil
}
