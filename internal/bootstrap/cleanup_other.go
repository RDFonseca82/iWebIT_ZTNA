//go:build !windows

package bootstrap

// ClearLocalState is only required by the Windows MSI uninstaller.
func ClearLocalState() error {
	return nil
}
