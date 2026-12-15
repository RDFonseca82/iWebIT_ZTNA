//go:build windows

package bootstrap

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

// ClearLocalState removes the current user's enrollment, company IdSync,
// remembered username, session metadata and diagnostics. It is invoked only by
// the MSI's real-uninstall path, never by an in-place upgrade.
func ClearLocalState() error {
	if err := registry.DeleteKey(registry.CURRENT_USER, `Software\iWebIT\ZTNA`); err != nil && err != registry.ErrNotExist {
		return err
	}
	configDirectory, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	stateDirectory := filepath.Join(configDirectory, "iWebIT", "ZTNA")
	if err := os.RemoveAll(stateDirectory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
