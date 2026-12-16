//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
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

func showConnectionDashboard(string, []tunnel.Endpoint, sessionTermination) {}

func selectCompany(context.Context, string, []bootstrap.CompanyRegistration, string) (int, string, error) {
	return -1, "", fmt.Errorf("a seleção de empresas só está disponível no agente Windows")
}

func discardReusableCompanyWindow() {}

func setCompanySwitchHandler(func(int) (string, *controlplane.UserClient, error)) {}

// The desktop client is Windows-only.  Keep the shared control flow buildable
// for Linux tooling without attempting to render a local graphical dialog.
func showNativeNotice(string, string) {}

func showNativeError(string, string) {}

func runAuthConsole(ctx context.Context, client *controlplane.UserClient, idSync string, _ dashboardSetup, _ sessionTermination) (controlplane.UserSession, error) {
	var empty controlplane.UserSession
	username, password, err := collectStartupCredentials(idSync)
	if err != nil {
		return empty, err
	}
	login, err := client.Login(ctx, username, password)
	if err != nil {
		return empty, err
	}
	if !login.MFARequired {
		return empty, fmt.Errorf("o Portal não exigiu MFA; o acesso por password isolada foi recusado")
	}
	if login.Method == "sms" {
		if err := client.RequestSMS(ctx, login.ChallengeToken); err != nil {
			return empty, err
		}
	}
	code, err := collectMFACode(login.Method)
	if err != nil {
		return empty, err
	}
	return client.VerifyMFA(ctx, login.ChallengeToken, strings.TrimSpace(code))
}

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
