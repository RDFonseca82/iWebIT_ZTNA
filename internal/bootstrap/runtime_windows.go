//go:build windows

package bootstrap

import (
	"os"
	"os/exec"
	"path/filepath"
)

// RuntimeDataDirectory is shared by every Windows profile, while each caller
// names its own log files. The MSI creates this directory and grants Builtin
// Users modify rights so the interactive per-user agent can write diagnostics.
func RuntimeDataDirectory() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "logs"), nil
}

// PrepareRuntimeDataDirectory runs from the elevated MSI install sequence.
func PrepareRuntimeDataDirectory() error {
	directory, err := RuntimeDataDirectory()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	// Use the language-independent Builtin Users SID. This grants write access
	// only to the agent logs directory, never to the executable files.
	return exec.Command("icacls.exe", directory, "/grant", "*S-1-5-32-545:(OI)(CI)M", "/T", "/C").Run()
}
