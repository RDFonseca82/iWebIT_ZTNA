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
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/bootstrap"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tray"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/updates"
	"golang.org/x/term"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--stop-existing":
			stopExistingAgentProcesses()
			return
		case "--cleanup":
			if err := bootstrap.ClearLocalState(); err != nil {
				log.Printf("cleanup of local ZTNA data failed: %v", err)
			}
			return
		case "--prepare-runtime":
			if err := bootstrap.PrepareRuntimeDataDirectory(); err != nil {
				log.Printf("preparation of common ZTNA log folder failed: %v", err)
				os.Exit(1)
			}
			return
		}
	}

	primary, release, openExisting, instanceErr := acquireSingleInstance()
	if instanceErr != nil {
		log.Fatalf("could not initialise the ZTNA single-instance guard: %v", instanceErr)
	}
	if !primary {
		return
	}
	defer release()
	closeLog := configureRuntimeLogger()
	defer closeLog()
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("fatal unhandled panic: %v\\n%s", recovered, debug.Stack())
		}
	}()
	if executable, executableErr := os.Executable(); executableErr == nil {
		log.Printf("agent started version=%s executable=%s", version, executable)
	}

	baseURL := "https://agent.iwebit.app/"
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	setAgentVersion(version)
	agentUpdater := updates.New(updates.Config{
		Repository: envOrDefault("IWEBIT_ZTNA_GITHUB_REPOSITORY", "RDFonseca82/iWebIT_ZTNA"),
		Interval:   6 * time.Hour,
		Version:    version,
	})
	setAgentUpdateInstallHandler(func(updateCtx context.Context) (bool, error) {
		return agentUpdater.InstallWindowsClient(updateCtx)
	})
	defer setAgentUpdateInstallHandler(nil)
	checkAgentUpdate := func() {
		info, checkErr := agentUpdater.WindowsClientUpdateInfo(ctx)
		status := agentUpdateStatus{CurrentVersion: version}
		if checkErr != nil {
			status.Message = "Não foi possível verificar atualizações"
		} else {
			status.LatestVersion = info.LatestVersion
			status.Available = info.Available
			if info.Available {
				status.Message = "Nova versão disponível"
			} else {
				status.Message = "Agente atualizado"
			}
		}
		setAgentUpdateSnapshot(status)
	}
	go func() {
		checkAgentUpdate()
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAgentUpdate()
			}
		}
	}()

	// Start the interactive shell before enrollment.  A network/API issue must
	// never make the process disappear without a tray icon or status message.
	states := make(chan tray.State, 8)
	openLogin := make(chan struct{}, 1)
	changePassword := make(chan struct{}, 1)
	reconfigureCompany := make(chan struct{}, 1)
	quitAgent := make(chan struct{}, 1)
	go tray.Run(states, openLogin, changePassword, reconfigureCompany, quitAgent)
	states <- tray.State{Mode: tray.Pending, Message: "A preparar o registo ZTNA…"}

	companies, companyErr := loadRegisteredCompanies()
	if companyErr != nil {
		log.Printf("ZTNA company registry load failed: %v", companyErr)
		states <- tray.State{Mode: tray.Disconnected, Message: "Não foi possível ler as empresas registadas.", OpenAvailable: true}
		companies = nil
	}
	// Preserve the MSI IdSync experience: a fresh installation with an
	// IDSYNC property enrolls automatically into the first company. Additional
	// companies are always added later from the multi-company selector.
	if len(companies) == 0 {
		if legacyIdSync := strings.TrimSpace(configuredIdSync()); legacyIdSync != "" {
			if company, enrollmentErr := registerCompanyEnrollment(ctx, baseURL, legacyIdSync, version); enrollmentErr == nil {
				companies, _ = bootstrap.UpsertCompany(company)
				log.Printf("Agente Windows registado automaticamente para o IdSync configurado.")
			} else {
				log.Printf("automatic initial enrollment failed: %v", enrollmentErr)
			}
		}
	}
	companies, _ = refreshRegisteredCompanies(ctx, baseURL, companies, version)
	var idSync string
	var agentKey, agentSecret string
	var client *controlplane.UserClient
	var err error
	activeCompanyIndex := -1
	if len(companies) == 0 {
		states <- tray.State{Mode: tray.Pending, Message: "Registe uma empresa para começar.", OpenAvailable: true}
	} else {
		states <- tray.State{Mode: tray.Pending, Message: "Escolha a empresa no agente iWebIT ZTNA.", OpenAvailable: true}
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

	// One lightweight poll per minute keeps the pending screen responsive while
	// avoiding needless API load across large deployments.
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	updateStarted := false
	var activeTunnels *tunnel.ClientManager
	var activeEndpoints []tunnel.Endpoint
	var activeConfigRevision int64
	var activeGatewayName string
	var lastLogFlush time.Time
	var lastWindowClosedAt time.Time
	loginAvailable := false
	sessionActive := false
	lastState := tray.State{Mode: tray.Inactive, Message: "A verificar o estado ZTNA…"}

	refreshStatus := func() {
		if client == nil {
			var anyReady bool
			companies, anyReady = refreshRegisteredCompanies(ctx, baseURL, companies, version)
			loginAvailable = anyReady
			message := "Escolha a empresa no agente iWebIT ZTNA."
			if len(companies) == 0 {
				message = "Registe uma empresa para começar."
			}
			state := tray.State{Mode: tray.Pending, Message: message, LoginAvailable: anyReady, OpenAvailable: true}
			states <- state
			lastState = state
			return
		}
		status, heartbeatErr := client.Heartbeat(ctx, version)
		if heartbeatErr != nil {
			message := "Não foi possível confirmar o estado da empresa selecionada. Será tentado novamente."
			state := tray.State{Mode: tray.Disconnected, Message: message, OpenAvailable: true}
			states <- state
			if lastState.Mode != state.Mode || lastState.Message != state.Message {
				record("warning", "agent.heartbeat_failed", heartbeatErr.Error())
				log.Printf("agent heartbeat failed: %v", heartbeatErr)
			}
			lastState = state
			loginAvailable = false
			return
		}
		if activeCompanyIndex >= 0 && activeCompanyIndex < len(companies) {
			companies[activeCompanyIndex].Status = status.Status
			companies[activeCompanyIndex].GatewayName = status.GatewayName
			companies[activeCompanyIndex].Message = status.Message
			companies[activeCompanyIndex].LoginAvailable = status.LoginAvailable && status.Status == "active" && strings.TrimSpace(status.GatewayName) != ""
			companies[activeCompanyIndex].LastCheckedAt = bootstrap.CompanyCheckedNow()
			if strings.TrimSpace(status.CompanyName) != "" {
				companies[activeCompanyIndex].CompanyName = status.CompanyName
			}
			_ = bootstrap.SaveCompanies(companies)
		}
		state := tray.State{Mode: tray.Pending, Message: status.Message, LoginAvailable: status.LoginAvailable, OpenAvailable: true}
		if status.GatewayName != "" {
			activeGatewayName = status.GatewayName
		}
		if !status.LoginAvailable && sessionActive {
			_ = client.Logout(context.Background())
			sessionActive = false
			if activeTunnels != nil {
				activeTunnels.Close()
				activeTunnels = nil
			}
			activeEndpoints = nil
			record("warning", "agent.session_revoked", "Sessão ZTNA terminada porque a gateway ou o agente deixou de estar ativo")
		}
		switch status.Status {
		case "active":
			state.Mode = tray.Inactive
			if sessionActive {
				state.Mode = tray.Connected
				state.Message = "Agente ativo e registado."
			}
		case "blocked":
			state.Mode = tray.Blocked
			sessionActive = false
		default:
			sessionActive = false
		}
		if !sessionActive && activeTunnels != nil {
			activeTunnels.Close()
			activeTunnels = nil
			activeEndpoints = nil
		}
		states <- state
		lastState = state
		loginAvailable = state.LoginAvailable
	}

	refreshStatus()

	handleOpen := func() {
		if sessionActive && len(activeEndpoints) > 0 {
			lastWindowClosedAt = time.Time{}
			showConnectionDashboard(activeGatewayName, activeEndpoints, func() {
				_ = client.Logout(context.Background())
				sessionActive = false
				lastWindowClosedAt = time.Time{}
				if activeTunnels != nil {
					activeTunnels.Close()
					activeTunnels = nil
				}
				activeEndpoints = nil
				states <- tray.State{Mode: tray.Inactive, Message: "Sessão terminada. Pode iniciar sessão novamente.", LoginAvailable: true, OpenAvailable: true}
				record("info", "agent.session_terminated", "Sessão ZTNA terminada pelo utilizador")
			})
			lastWindowClosedAt = time.Now()
			return
		}
		selectedIndex, newIdSync, selectionErr := selectCompany(ctx, baseURL, companies, version)
		if selectionErr != nil {
			return
		}
		if strings.TrimSpace(newIdSync) == "" {
			// The selector can discover a company while it is open. Reload the
			// persisted registry before resolving its returned index.
			companies, _ = loadRegisteredCompanies()
			companies, _ = refreshRegisteredCompanies(ctx, baseURL, companies, version)
		}
		if strings.TrimSpace(newIdSync) != "" {
			company, enrollmentErr := registerCompanyEnrollment(ctx, baseURL, strings.TrimSpace(newIdSync), version)
			if enrollmentErr != nil {
				record("error", "agent.company_registration_failed", enrollmentErr.Error())
				go showNativeError("Registo da empresa", "Não foi possível registar o IdSync.\n\n"+enrollmentErr.Error())
				return
			}
			companies, _ = bootstrap.UpsertCompany(company)
			states <- tray.State{Mode: tray.Pending, Message: "Empresa registada. Aguarda associação a uma gateway.", OpenAvailable: true}
			refreshStatus()
			return
		}
		if selectedIndex < 0 || selectedIndex >= len(companies) {
			return
		}
		activeCompanyIndex = selectedIndex
		selectedCompany := companies[selectedIndex]
		idSync = selectedCompany.IdSync
		agentKey, agentSecret = selectedCompany.AgentKey, selectedCompany.AgentSecret
		client, err = controlplane.NewUserClient(baseURL, agentKey, agentSecret)
		if err != nil {
			go showNativeError("iWebIT ZTNA", "Não foi possível preparar a empresa selecionada.")
			return
		}
		loginAvailable = selectedCompany.LoginAvailable
		activeGatewayName = selectedCompany.GatewayName
		refreshStatus()
		if !loginAvailable {
			go showNativeNotice("iWebIT ZTNA", "Esta empresa ainda não está ativa ou não tem uma gateway associada.")
			return
		}
		setCompanySwitchHandler(func(index int) (string, *controlplane.UserClient, error) {
			if index < 0 || index >= len(companies) || !companies[index].LoginAvailable {
				return "", nil, errors.New("esta empresa ainda não tem uma gateway ativa")
			}
			activeCompanyIndex = index
			selected := companies[index]
			idSync = selected.IdSync
			agentKey, agentSecret = selected.AgentKey, selected.AgentSecret
			nextClient, clientErr := controlplane.NewUserClient(baseURL, agentKey, agentSecret)
			if clientErr != nil {
				return "", nil, clientErr
			}
			client = nextClient
			activeGatewayName = selected.GatewayName
			loginAvailable = selected.LoginAvailable
			return idSync, client, nil
		})
		authErr := authenticateUser(ctx, client, idSync, record, func(session controlplane.UserSession) (string, []tunnel.Endpoint, error) {
			if err := applyConfiguration(ctx, client, &updateStarted); err != nil {
				_ = client.Logout(context.Background())
				states <- tray.State{Mode: tray.Disconnected, Message: "A sessão foi autenticada, mas a configuração ZTNA não está disponível.", LoginAvailable: true}
				return "", nil, fmt.Errorf("não foi possível obter a configuração ZTNA: %w", err)
			}
			config, configErr := client.Config(ctx)
			if configErr != nil {
				_ = client.Logout(context.Background())
				states <- tray.State{Mode: tray.Disconnected, Message: "A configuração ZTNA não está disponível.", LoginAvailable: true}
				return "", nil, fmt.Errorf("não foi possível confirmar as aplicações autorizadas: %w", configErr)
			}
			if activeTunnels != nil {
				activeTunnels.Close()
				activeTunnels = nil
			}
			activeEndpoints = nil
			manager, endpoints, tunnelErr := tunnel.StartClient(ctx, config.Applications, func(ticketContext context.Context, applicationID int) (tunnel.ClientTicket, error) {
				issued, issueErr := client.TunnelTicket(ticketContext, applicationID)
				return tunnel.ClientTicket{RelayURL: issued.RelayURL, Ticket: issued.Ticket}, issueErr
			})
			if tunnelErr != nil || len(endpoints) == 0 {
				if manager != nil {
					manager.Close()
				}
				_ = client.Logout(context.Background())
				states <- tray.State{Mode: tray.Disconnected, Message: "Não foi possível criar os endpoints ZTNA autorizados.", LoginAvailable: true}
				if tunnelErr != nil {
					return "", nil, fmt.Errorf("a sessão foi terminada por segurança: %w", tunnelErr)
				}
				return "", nil, errors.New("a sessão foi terminada por segurança: não existem aplicações compatíveis autorizadas")
			}
			activeTunnels = manager
			activeEndpoints = endpoints
			activeConfigRevision = config.Revision
			lastWindowClosedAt = time.Time{}
			sessionActive = true
			watchTunnels := activeTunnels
			go func() {
				for {
					select {
					case failure := <-watchTunnels.Failures():
						message := fmt.Sprintf("%s: %v", failure.Endpoint.Name, failure.Err)
						record("error", "agent.tunnel_connection_failed", message)
						log.Printf("ZTNA tunnel closed: %s", message)
						states <- tray.State{Mode: tray.Disconnected, Message: "Falhou a ligação à aplicação " + failure.Endpoint.Name + ".", LoginAvailable: true}
						if !isInformationalTunnelClosure(failure.Err) {
							go showNativeError("Ligação ZTNA interrompida", message)
						}
					case <-watchTunnels.Done():
						return
					}
				}
			}()
			for _, endpoint := range endpoints {
				log.Printf("ZTNA local endpoint %s (%s) ready at %s; relay connection starts when opened", endpoint.Name, endpoint.Protocol, endpoint.Address)
			}
			record("info", "agent.authenticated", "Sessão ZTNA autenticada; configuração e permissões obtidas do Portal")
			refreshStatus()
			return activeGatewayName, endpoints, nil
		}, func() {
			sessionActive = false
			lastWindowClosedAt = time.Time{}
			if activeTunnels != nil {
				activeTunnels.Close()
				activeTunnels = nil
			}
			activeEndpoints = nil
			states <- tray.State{Mode: tray.Inactive, Message: "Sessão terminada. Pode iniciar sessão novamente.", LoginAvailable: true}
			record("info", "agent.session_terminated", "Sessão ZTNA terminada pelo utilizador")
		})
		setCompanySwitchHandler(nil)
		if authErr != nil {
			err := authErr
			lowerErr := strings.ToLower(err.Error())
			if strings.Contains(err.Error(), "session_terminated_by_user") || strings.Contains(lowerErr, "janela ztna foi fechada") || strings.Contains(lowerErr, "seleção de empresa cancelada") {
				return
			}
			record("error", "agent.login_failed", err.Error())
			if activeTunnels != nil && !sessionActive {
				activeTunnels.Close()
				activeTunnels = nil
			}
			states <- tray.State{Mode: tray.Inactive, Message: "Não foi possível iniciar sessão. Verifique os dados e tente novamente.", LoginAvailable: true}
			log.Printf("ZTNA login failed: %v", err)
			go showNativeError("Não foi possível iniciar sessão", userFacingLoginError(err))
			return
		}
		lastWindowClosedAt = time.Now()
	}

	for {
		if time.Since(lastLogFlush) >= 5*time.Minute {
			if client == nil {
				// No company has been selected yet. Keep events in the local
				// buffer; upload starts as soon as an enrolled client exists.
				lastLogFlush = time.Now()
			} else if err := runtimeLogs.Flush(ctx, 100, client.Logs); err != nil {
				log.Printf("runtime log batch upload failed: %v", err)
			} else {
				lastLogFlush = time.Now()
			}
		}

		select {
		case <-openLogin:
			handleOpen()
		case <-openExisting:
			handleOpen()
		case <-reconfigureCompany:
			_, newIdSync, selectionErr := selectCompany(ctx, baseURL, companies, version)
			if selectionErr != nil || strings.TrimSpace(newIdSync) == "" {
				continue
			}
			company, enrollmentErr := registerCompanyEnrollment(ctx, baseURL, strings.TrimSpace(newIdSync), version)
			if enrollmentErr != nil {
				record("error", "agent.company_registration_failed", enrollmentErr.Error())
				go showNativeError("Registo da empresa", "Não foi possível registar o IdSync.\n\n"+enrollmentErr.Error())
				continue
			}
			companies, _ = bootstrap.UpsertCompany(company)
			record("info", "agent.company_registered", "Nova empresa ZTNA registada neste computador")
			states <- tray.State{Mode: tray.Pending, Message: "Empresa registada. Aguarda associação a uma gateway.", OpenAvailable: true}
			refreshStatus()
		case <-changePassword:
			if !sessionActive {
				continue
			}
			if err := changePasswordFlow(ctx, client); err != nil {
				record("error", "agent.password_change_failed", err.Error())
				log.Printf("alteração de password falhou: %v", err)
			} else {
				record("info", "agent.password_changed", "Password ZTNA alterada")
				log.Println("password ZTNA alterada com sucesso")
			}
		case <-quitAgent:
			if client != nil {
				_ = client.Logout(context.Background())
			}
			if activeTunnels != nil {
				activeTunnels.Close()
			}
			states <- tray.State{Mode: tray.Inactive, Message: "ZTNA desligado."}
			return
		case <-ctx.Done():
			if client != nil {
				_ = client.Logout(context.Background())
			}
			if activeTunnels != nil {
				activeTunnels.Close()
			}
			states <- tray.State{Mode: tray.Inactive, Message: "ZTNA desligado."}
			return
		case <-ticker.C:
			if !sessionActive {
				companies, loginAvailable = refreshRegisteredCompanies(ctx, baseURL, companies, version)
				states <- tray.State{Mode: tray.Pending, Message: "Escolha a empresa no agente iWebIT ZTNA.", LoginAvailable: loginAvailable, OpenAvailable: true}
			}
			if sessionActive {
				config, configErr := client.Config(ctx)
				if configErr != nil {
					states <- tray.State{Mode: tray.Disconnected, Message: "A ligação ZTNA foi interrompida. Será tentada nova ligação.", LoginAvailable: true}
					log.Printf("ZTNA configuration read failed: %v", configErr)
				} else if !lastWindowClosedAt.IsZero() && activeTunnels != nil && time.Since(lastWindowClosedAt) >= 5*time.Minute && activeTunnels.IdleDuration() >= 5*time.Minute {
					_ = client.Logout(context.Background())
					sessionActive = false
					if activeTunnels != nil {
						activeTunnels.Close()
						activeTunnels = nil
					}
					activeEndpoints = nil
					record("warning", "agent.inactivity_disconnect", "ZTNA desligado após 5 minutos sem utilização da consola nem tráfego nos túneis")
				} else if config.Revision != activeConfigRevision {
					replacement, replacementEndpoints, replacementErr := tunnel.StartClient(ctx, config.Applications, func(ticketContext context.Context, applicationID int) (tunnel.ClientTicket, error) {
						issued, issueErr := client.TunnelTicket(ticketContext, applicationID)
						return tunnel.ClientTicket{RelayURL: issued.RelayURL, Ticket: issued.Ticket}, issueErr
					})
					if replacementErr != nil || len(replacementEndpoints) == 0 {
						if replacement != nil {
							replacement.Close()
						}
						message := "Não foi possível aplicar a atualização de aplicações autorizadas."
						if replacementErr != nil {
							message += " " + replacementErr.Error()
						}
						record("warning", "agent.application_sync_failed", message)
						log.Printf("ZTNA application sync failed: %s", message)
					} else {
						previous := activeTunnels
						activeTunnels = replacement
						activeEndpoints = replacementEndpoints
						activeConfigRevision = config.Revision
						if previous != nil {
							previous.Close()
						}
						record("info", "agent.applications_updated", fmt.Sprintf("Aplicações ZTNA atualizadas automaticamente; revisão %d", config.Revision))
						states <- tray.State{Mode: tray.Connected, Message: "Aplicações ZTNA atualizadas automaticamente.", LoginAvailable: true}
						log.Printf("ZTNA applications updated automatically; revision=%d applications=%d", config.Revision, len(replacementEndpoints))
					}
				}
			}
			refreshStatus()
		}
	}
}

// Normal relay/gateway shutdowns are useful in diagnostics but should not
// interrupt the user with a modal error dialog.
func isInformationalTunnelClosure(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"websocket: close 1000",
		"websocket: close 1001",
		"websocket: close 1006",
		"unexpected eof",
		"use of closed network connection",
		"context canceled",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

type dashboardSetup func(controlplane.UserSession) (string, []tunnel.Endpoint, error)
type sessionTermination func()

func authenticateUser(ctx context.Context, client *controlplane.UserClient, idSync string, record func(string, string, string), setup dashboardSetup, terminate sessionTermination) error {
	session, err := runAuthConsole(ctx, client, idSync, setup, terminate)
	if err != nil {
		return err
	}
	if err := saveSession(session); err != nil {
		log.Printf("warning: could not persist session metadata: %v", err)
	}
	record("info", "agent.mfa_verified", "MFA ZTNA validado")
	log.Printf("ZTNA user authenticated; session expires at %s", session.ExpiresAt)
	return nil
}

func userFacingLoginError(err error) string {
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "mfa") && strings.Contains(message, "não exigiu"):
		return "Este utilizador ainda não tem MFA ativo no Portal. Por segurança, o acesso ZTNA exige MFA. Peça ao administrador para configurar MFA antes de voltar a tentar."
	case strings.Contains(message, "401"), strings.Contains(message, "403"), strings.Contains(message, "password"), strings.Contains(message, "credenciais"):
		return "O utilizador ou a password não foram aceites. Confirme os dados e tente novamente."
	default:
		return "Não foi possível validar a sessão ZTNA. Verifique a ligação à Internet e tente novamente.\n\nDetalhe: " + err.Error()
	}
}

func applyConfiguration(ctx context.Context, client *controlplane.UserClient, updateStarted *bool) error {
	config, err := client.Config(ctx)
	if err != nil {
		return err
	}
	log.Printf("Portal revision=%d permitted_applications=%d relay=%s", config.Revision, len(config.Applications), config.RelayURL)
	if strings.TrimSpace(config.RelayURL) == "" {
		return errors.New("o relay ZTNA não está configurado para esta gateway; o administrador deve definir ZTNA_RELAY_URL no Portal")
	}
	if config.AutoUpdateEnabled && !*updateStarted {
		*updateStarted = true
		go updates.New(updates.Config{
			Repository:   envOrDefault("IWEBIT_ZTNA_GITHUB_REPOSITORY", "RDFonseca82/iWebIT_ZTNA"),
			Channel:      config.UpdateChannel,
			Interval:     6 * time.Hour,
			RestartAfter: true,
			Version:      version,
		}).RunWindowsClient(ctx)
	}
	return nil
}

func configureRuntimeLogger() func() {
	directory, err := bootstrap.RuntimeDataDirectory()
	if err != nil {
		return func() {}
	}
	if err := os.MkdirAll(directory, 0770); err != nil {
		return func() {}
	}
	path := filepath.Join(directory, userScopedRuntimeFile("diagnostics", ".log"))
	_ = rotateDiagnosticLog(path, 5*1024*1024)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0660)
	if err != nil {
		return func() {}
	}
	log.SetOutput(file)
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetPrefix("iWebIT ZTNA ")
	log.Printf("diagnostics log started: %s", path)
	return func() { _ = file.Close() }
}

func rotateDiagnosticLog(path string, maximumSize int64) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size() < maximumSize {
		return nil
	}
	backup := path + ".1"
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(path, backup)
}

func changePasswordFlow(ctx context.Context, client *controlplane.UserClient) error {
	current, next, confirmation, err := collectPasswordChange()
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
	directory, err := bootstrap.RuntimeDataDirectory()
	if err != nil {
		return filepath.Join(os.TempDir(), userScopedRuntimeFile("runtime-logs", ".jsonl"))
	}
	return filepath.Join(directory, userScopedRuntimeFile("runtime-logs", ".jsonl"))
}

func userScopedRuntimeFile(prefix, extension string) string {
	name := strings.TrimSpace(os.Getenv("USERNAME"))
	if name == "" {
		name = "default"
	}
	name = strings.Map(func(value rune) rune {
		if (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z') || (value >= '0' && value <= '9') || value == '-' || value == '_' {
			return value
		}
		return '_'
	}, name)
	return prefix + "-" + name + extension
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
	// The bearer token must remain process-memory only.  The local file is
	// intentionally just operational metadata and cannot revive a session.
	data, err := json.MarshalIndent(struct {
		ExpiresAt string `json:"expires_at"`
	}{ExpiresAt: session.ExpiresAt}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "session.json"), data, 0600)
}
