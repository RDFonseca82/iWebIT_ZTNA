//go:build !windows

package main

import (
	"os"
	"strings"
)

func configuredIdSync() string {
	return strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_ID_SYNC"))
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
