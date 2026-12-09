package agent

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/config"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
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

	credentials, err := config.ReadCredentials(a.config.CredentialsPath)
	if err != nil {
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
			return err
		}
	}

	client, err := controlplane.NewHMACClient(
		a.config.ControlPlaneURL, credentials.ConnectorKey, credentials.IDSync, credentials.APIKey,
	)
	if err != nil {
		return err
	}

	portalConfig, err := client.Config(ctx)
	portalConfigLoaded := false
	if err != nil {
		log.Printf("initial Portal configuration read failed: %v", err)
	} else {
		portalConfigLoaded = true
		a.applyPortalConfig(portalConfig)
	}

	if portalConfigLoaded && a.config.AutoUpdate {
		updater := updates.New(updates.Config{
			Repository:  a.config.GitHubRepository,
			Channel:     a.config.UpdateChannel,
			Interval:    a.config.UpdateInterval,
			RestartAfter: a.config.RestartAfterUpdate,
			Version:     a.config.Version,
		})
		go updater.Run(ctx)
	}

	transport := "pending"
	var revision int64
	if portalConfig.Revision > 0 {
		revision = portalConfig.Revision
	}
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			nextRevision, heartbeatErr := client.Heartbeat(ctx, a.config.Version, transport, 0, revision, "")
			if heartbeatErr != nil {
				log.Printf("heartbeat failed: %v", heartbeatErr)
			} else if nextRevision > 0 {
				revision = nextRevision
			}

			nextConfig, configErr := client.Config(ctx)
			if configErr != nil {
				log.Printf("Portal configuration read failed: %v", configErr)
			} else {
				a.applyPortalConfig(nextConfig)
				revision = nextConfig.Revision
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

