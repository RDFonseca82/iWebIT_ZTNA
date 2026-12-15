//go:build !windows

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
)

func configuredIdSync() string {
	return strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_ID_SYNC"))
}

// The interactive enrollment fallback is Windows-specific because the tray
// client only ships for Windows.  Keep non-Windows builds explicit so tests
// and future command-line tooling fail safely instead of registering without
// the company IdSync.
func ensureConfiguredIdSync() (string, error) {
	idSync := configuredIdSync()
	if idSync == "" {
		return "", fmt.Errorf("IWEBIT_ZTNA_ID_SYNC is required for first registration")
	}
	return idSync, nil
}

func showConnectionDashboard(string, []tunnel.Endpoint) {}

// The desktop client is Windows-only.  Keep the shared control flow buildable
// for Linux tooling without attempting to render a local graphical dialog.
func showNativeNotice(string, string) {}

func showNativeError(string, string) {}

func collectStartupCredentials(idSync string) (string, string, error) {
	username := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_USERNAME"))
	password := os.Getenv("IWEBIT_ZTNA_PASSWORD")
	if username == "" {
		username = prompt("Utilizador ZTNA: ")
	}
	if password == "" {
		var err error
		password, err = readSecret("Password ZTNA: ")
		if err != nil {
			return "", "", err
		}
	}
	return username, password, nil
}

func collectMFACode(method string) (string, error) {
	return readSecret("Código MFA: ")
}

func collectPasswordChange() (string, string, string, error) {
	current, err := readSecret("Password atual: ")
	if err != nil {
		return "", "", "", err
	}
	next, err := readSecret("Nova password: ")
	if err != nil {
		return "", "", "", err
	}
	confirmation, err := readSecret("Confirmar nova password: ")
	return current, next, confirmation, err
}


// prepareCompanyReconfiguration is implemented by the Windows desktop client.
func prepareCompanyReconfiguration() error {
	return nil
}
