//go:build !windows

package bootstrap

import (
	"os"
	"path/filepath"
)

func RuntimeDataDirectory() (string, error) {
	return filepath.Join(os.TempDir(), "iwebit-ztna"), nil
}

func PrepareRuntimeDataDirectory() error {
	directory, err := RuntimeDataDirectory()
	if err != nil {
		return err
	}
	return os.MkdirAll(directory, 0700)
}
