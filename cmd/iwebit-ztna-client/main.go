package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/activity"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tray"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/updates"
	"golang.org/x/term"
)

var version = "dev"

func main() {
	baseURL := "https://agent.iwebit.app/"
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	agentKey, agentSecret := bootstrap.AgentIdentity()
	if agentKey == "" || agentSecret == "" {
		idSync := bootstrap.IdSync()
		if idSync == "" {
			log.Fatal("IWEBIT_ZTNA_ID_SYNC is required for first registration")
		}
		hostname, _ := os.Hostname()
		identity, err := controlplane.EnrollWindowsAgent(ctx, baseURL, idSync, hostname, os.Getenv("USERNAME"), version)
		if err != nil {
			log.Fatal(err)
		}
		if err := bootstrap.SaveAgentIdentity(identity.AgentKey, identity.AgentSecret); err != nil {
			log.Printf("warning: could not persist Windows agent identity: %v", err)
		}
		agentKey, agentSecret = identity.AgentKey, identity.AgentSecret
		if identity.Status != "active" {
			log.Fatalf("Agente Windows registado e pendente de associação a uma gateway no Portal (estado: %s)", identity.Status)
		}
	}

	client, err := controlplane.NewUserClient(baseURL, agentKey, agentSecret)
	if err != nil {
		log.Fatal(err)
	}
	runtimeLogs := logbuffer.New(runtimeLogPath())
	record := func(severity, eventType, message string) {
		if err := runtimeLogs.Add(logbuffer.Event{
			Severity: severity, EventType: eventType, Message: message, OccurredAt: time.Now().UTC(),
		}); err != nil {
			log.Printf("runtime log buffer write failed: %v", err)
		}
	}
	record("info", "agent.started", "Agente ZTNA iniciado")

	states := make(chan tray.State, 4)
	changePassword := make(chan struct{}, 1)
	quitAgent := make(chan struct{}, 1)
	go tray.Run(states, changePassword, quitAgent)
	states <- tray.Inactive

	username := strings.TrimSpace(os.Getenv("IWEBIT_ZTNA_USERNAME"))
	if username == "" {
		username = prompt("Utilizador ZTNA: ")
	}
	password := os.Getenv("IWEBIT_ZTNA_PASSWORD")
	if password == "" {
		password, err = readSecret("Password ZTNA: ")
		if err != nil {
			log.Fatal(err)
		}
	}

	login, err := client.Login(ctx, username, password)
	if err != nil {
		record("error", "agent.login_failed", err.Error())
		log.Fatal(err)
	}
	if !login.MFARequired {
		log.Fatal("Portal did not require MFA; refusing password-only ZTNA access")
	}
	if login.Method == "sms" {
		if err := client.RequestSMS(ctx, login.ChallengeToken); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Código MFA enviado por SMS.")
	} else {
		fmt.Println("Introduza o código do Google Authenticator.")
	}
	code, err := readSecret("Código MFA: ")
	if err != nil {
		log.Fatal(err)
	}
	session, err := client.VerifyMFA(ctx, login.ChallengeToken, strings.TrimSpace(code))
	if err != nil {
		record("error", "agent.mfa_failed", err.Error())
		log.Fatal(err)
	}
	if err := saveSession(session); err != nil {
		log.Printf("warning: could not save session metadata: %v", err)
	}

	states <- tray.Connected
	record("info", "agent.authenticated", "Sessão ZTNA autenticada")
	log.Printf("ZTNA client authenticated; session expires at %s", session.ExpiresAt)
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	updateStarted := false
	lastLogFlush := time.Now()

	for {
		if err := client.Heartbeat(ctx, version); err != nil {
			states <- tray.Disconnected
			record("error", "agent.heartbeat_failed", err.Error())
			log.Printf("agent heartbeat failed: %v", err)
		} else {
			record("info", "agent.heartbeat", "Heartbeat enviado")
		}
		config, err := client.Config(ctx)
		if err != nil {
			states <- tray.Disconnected
			record("error", "agent.config_read_failed", err.Error())
			log.Printf("configuration read failed: %v", err)
		} else {
			states <- tray.Connected
			record("info", "agent.config_refreshed", "Configuração ZTNA atualizada")
			log.Printf("Portal revision=%d permitted_applications=%d relay=%s", config.Revision, len(config.Applications), config.RelayURL)
			if config.InactivityTimeoutMinutes > 0 &&
				activity.IdleDuration() >= time.Duration(config.InactivityTimeoutMinutes)*time.Minute {
				_ = client.Logout(context.Background())
				states <- tray.Inactive
				record("warning", "agent.inactivity_disconnect", fmt.Sprintf("ZTNA desligado por inatividade após %d minutos", config.InactivityTimeoutMinutes))
				log.Printf("ZTNA desligado por inatividade após %d minutos", config.InactivityTimeoutMinutes)
				return
			}
			if config.AutoUpdateEnabled && !updateStarted {
				updateStarted = true
				go updates.New(updates.Config{
					Repository:  envOrDefault("IWEBIT_ZTNA_GITHUB_REPOSITORY", "RDFonseca82/iWebIT_ZTNA"),
					Channel:     config.UpdateChannel,
					Interval:    6 * time.Hour,
					RestartAfter: true,
					Version:     version,
				}).RunWindowsClient(ctx)
			}
		}
		if time.Since(lastLogFlush) >= 5*time.Minute {
			if err := runtimeLogs.Flush(ctx, 100, client.Logs); err != nil {
				log.Printf("runtime log batch upload failed: %v", err)
			} else {
				lastLogFlush = time.Now()
			}
		}

		select {
		case <-changePassword:
			if err := changePasswordFlow(ctx, client); err != nil {
				record("error", "agent.password_change_failed", err.Error())
				log.Printf("alteração de password falhou: %v", err)
			} else {
				record("info", "agent.password_changed", "Password ZTNA alterada")
				log.Println("password ZTNA alterada com sucesso")
			}
		case <-quitAgent:
			_ = client.Logout(context.Background())
			states <- tray.Inactive
			return
		case <-ctx.Done():
			_ = client.Logout(context.Background())
			states <- tray.Inactive
			return
		case <-ticker.C:
		}
	}
}

func changePasswordFlow(ctx context.Context, client *controlplane.UserClient) error {
	current, err := readSecret("Password atual: ")
	if err != nil {
		return err
	}
	next, err := readSecret("Nova password: ")
	if err != nil {
		return err
	}
	confirmation, err := readSecret("Confirmar nova password: ")
	if err != nil {
		return err
	}
	if next == "" || next != confirmation {
		return errors.New("as passwords novas não coincidem ou estão vazias")
	}
	return client.ChangePassword(ctx, current, next)
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func prompt(label string) string {
	fmt.Print(label)
	var value string
	_, _ = fmt.Scanln(&value)
	return strings.TrimSpace(value)
}

func readSecret(label string) (string, error) {
	fmt.Print(label)
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("interactive terminal is required for password/MFA input")
	}
	value, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return string(value), err
}

func runtimeLogPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "iwebit-ztna-runtime-logs.jsonl")
	}
	return filepath.Join(dir, "iWebIT", "ZTNA", "runtime-logs.jsonl")
}

func saveSession(session controlplane.UserSession) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "iWebIT", "ZTNA")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "session.json"), data, 0600)
}
