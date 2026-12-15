package agent

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/config"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/hostmetrics"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/logbuffer"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tunnel"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/updates"
)

type Agent struct {
	config config.Config
}

func New(cfg config.Config) *Agent {
	return &Agent{config: cfg}
}

func (a *Agent) Run(ctx context.Context) error {
	if err := a.config.EnsureDataDir(); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	runtimeLogs := logbuffer.New(filepath.Join(a.config.DataDir, "runtime-logs.jsonl"))
	record := func(severity, eventType, message string) {
		if err := runtimeLogs.Add(logbuffer.Event{
			Severity: severity, EventType: eventType, Message: message, OccurredAt: time.Now().UTC(),
		}); err != nil {
			log.Printf("runtime log buffer write failed: %v", err)
		}
	}
	record("info", "gateway.started", "Gateway ZTNA iniciada")

	credentials, err := config.ReadCredentials(a.config.CredentialsPath)
	if err != nil {
		record("error", "gateway.credentials_read_failed", err.Error())
		return err
	}
	if credentials == nil {
		if a.config.EnrollmentToken == "" {
			return fmt.Errorf("connector is not enrolled and IWEBIT_ZTNA_ENROLLMENT_TOKEN is empty")
		}
		if a.config.EnrollmentIDSync == "" {
			return fmt.Errorf("connector is not enrolled and IWEBIT_ZTNA_ID_SYNC is empty")
		}
		credentials, err = a.enroll(ctx)
		if err != nil {
			record("error", "gateway.enrollment_failed", err.Error())
			return err
		}
		record("info", "gateway.enrolled", "Gateway registada no Portal")
	}

	client, err := controlplane.NewHMACClient(
		a.config.ControlPlaneURL, credentials.ConnectorKey, credentials.IDSync, credentials.APIKey,
	)
	if err != nil {
		record("error", "gateway.client_init_failed", err.Error())
		return err
	}

	portalConfig, err := client.Config(ctx)
	portalConfigLoaded := false
	if err != nil {
		record("error", "gateway.config_read_failed", err.Error())
		log.Printf("initial Portal configuration read failed: %v", err)
	} else {
		portalConfigLoaded = true
		a.applyPortalConfig(portalConfig)
	}

	if portalConfigLoaded && a.config.AutoUpdate {
		updater := updates.New(updates.Config{
			Repository:   a.config.GitHubRepository,
			Channel:      a.config.UpdateChannel,
			Interval:     a.config.UpdateInterval,
			RestartAfter: a.config.RestartAfterUpdate,
			Version:      a.config.Version,
		})
		go updater.Run(ctx)
	}
	// The gateway must be able to recover when the central relay is configured
	// after installation.  Previously RunGateway was started only once during
	// boot, which left an already-installed gateway permanently pending when
	// the Portal had initially returned an empty RelayURL.
	var gatewayMu sync.RWMutex
	var gatewayStats tunnel.GatewayStats
	var hostSampler hostmetrics.Sampler
	gatewayConfig := portalConfig
	var gatewayCancel context.CancelFunc
	activeRelayURL := ""
	transport := "pending"
	startGateway := func(next controlplane.PortalConfig) {
		relayURL := strings.TrimRight(strings.TrimSpace(next.RelayURL), "/")
		gatewayMu.Lock()
		gatewayConfig = next
		gatewayMu.Unlock()

		if relayURL == activeRelayURL {
			return
		}
		if gatewayCancel != nil {
			gatewayCancel()
			gatewayCancel = nil
		}
		activeRelayURL = relayURL
		if relayURL == "" {
			transport = "pending"
			return
		}

		gatewayContext, cancel := context.WithCancel(ctx)
		gatewayCancel = cancel
		transport = "relay"
		go tunnel.RunGateway(gatewayContext, tunnel.GatewayOptions{
			RelayURL: relayURL,
			Ticket: func(ticketContext context.Context) (string, error) {
				issued, issueErr := client.RelayTicket(ticketContext)
				return issued.Ticket, issueErr
			},
			Stats: &gatewayStats,
		Applications: func() []map[string]any {
				gatewayMu.RLock()
				defer gatewayMu.RUnlock()
				return append([]map[string]any(nil), gatewayConfig.Applications...)
			},
		})
	}
	if portalConfigLoaded {
		startGateway(portalConfig)
	}
	defer func() {
		if gatewayCancel != nil {
			gatewayCancel()
		}
	}()
	var revision int64
	if portalConfig.Revision > 0 {
		revision = portalConfig.Revision
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	lastLogFlush := time.Now()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			metrics := hostSampler.Sample()
			activeTunnels, activeSessions, bytesReceived, bytesSent := gatewayStats.Snapshot()
			telemetry := controlplane.GatewayTelemetry{
				ActiveTunnels: activeTunnels, ActiveSessions: activeSessions,
				BytesReceived: bytesReceived, BytesSent: bytesSent,
			}
			// Linux host metrics are optional; the heartbeat remains valid if a
			// particular /proc or filesystem metric is unavailable.
			if metrics.CPUPercent != nil {
				telemetry.CPUPercent = metrics.CPUPercent
				telemetry.MemoryUsedBytes = metrics.MemoryUsedBytes
				telemetry.MemoryTotalBytes = metrics.MemoryTotalBytes
				telemetry.DiskUsedBytes = metrics.DiskUsedBytes
				telemetry.DiskTotalBytes = metrics.DiskTotalBytes
				telemetry.Load1 = metrics.Load1
				telemetry.Load5 = metrics.Load5
				telemetry.Load15 = metrics.Load15
				telemetry.UptimeSeconds = metrics.UptimeSeconds
			}
			nextRevision, heartbeatErr := client.Heartbeat(ctx, a.config.Version, transport, 0, revision, "", telemetry)
			if heartbeatErr != nil {
				record("error", "gateway.heartbeat_failed", heartbeatErr.Error())
				log.Printf("heartbeat failed: %v", heartbeatErr)
			} else {
				record("info", "gateway.heartbeat", "Heartbeat enviado")
				if nextRevision > 0 {
					revision = nextRevision
				}
			}

			nextConfig, configErr := client.Config(ctx)
			if configErr != nil {
				record("error", "gateway.config_read_failed", configErr.Error())
				log.Printf("Portal configuration read failed: %v", configErr)
			} else {
				a.applyPortalConfig(nextConfig)
				revision = nextConfig.Revision
				startGateway(nextConfig)
				record("info", "gateway.config_refreshed", "Configuração atualizada")
			}
			if time.Since(lastLogFlush) >= 5*time.Minute {
				if err := runtimeLogs.Flush(ctx, 100, client.Logs); err != nil {
					log.Printf("runtime log batch upload failed: %v", err)
				} else {
					lastLogFlush = time.Now()
				}
			}
			timer.Reset(a.heartbeatInterval())
		}
	}
}

func (a *Agent) enroll(ctx context.Context) (*config.Credentials, error) {
	if a.config.EnrollmentIDSync == "" {
		return nil, fmt.Errorf("IWEBIT_ZTNA_ID_SYNC is required for enrollment")
	}
	_, _, publicKey, err := controlplane.GenerateEnrollmentKeypair("iwebit-ztna-connector")
	if err != nil {
		return nil, fmt.Errorf("generate enrollment keypair: %w", err)
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = "iwebit-ztna-connector"
	}
	response, err := controlplane.EnrollWithToken(
		ctx, a.config.ControlPlaneURL, a.config.EnrollmentToken, name,
		a.config.EnrollmentIDSync, a.config.Version, publicKey,
	)
	if err != nil {
		return nil, err
	}
	credentials := &config.Credentials{
		ConnectorID:  response.Connector.ConnectorKey,
		TenantID:     fmt.Sprintf("%d", response.Connector.CompanyID),
		ConnectorKey: response.Connector.ConnectorKey,
		IDSync:       response.Connector.IDSync,
		APIKey:       response.Connector.APIKey,
	}
	if err := config.WriteCredentials(a.config.CredentialsPath, *credentials); err != nil {
		return nil, fmt.Errorf("persist connector credentials: %w", err)
	}
	log.Printf("enrolled connector %s for tenant %s", credentials.ConnectorKey, credentials.TenantID)
	return credentials, nil
}

func (a *Agent) applyPortalConfig(portal controlplane.PortalConfig) {
	if portal.HeartbeatSeconds >= 15 && portal.HeartbeatSeconds <= 3600 {
		a.config.HeartbeatInterval = time.Duration(portal.HeartbeatSeconds) * time.Second
	}
	a.config.AutoUpdate = portal.AutoUpdateEnabled
	if portal.UpdateChannel != "" {
		a.config.UpdateChannel = portal.UpdateChannel
	}
}

func (a *Agent) heartbeatInterval() time.Duration {
	if a.config.HeartbeatInterval < 15*time.Second {
		return 60 * time.Second
	}
	return a.config.HeartbeatInterval
}
