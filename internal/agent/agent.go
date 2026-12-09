package agent

import (
	"context"
	"fmt"
	"log"
	"runtime"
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
		credentials, err = a.enroll(ctx)
		if err != nil {
			return err
		}
	}

	client, err := controlplane.New(a.config.ControlPlaneURL, credentials)
	if err != nil {
		return err
	}

	if a.config.AutoUpdate {
		updater := updates.New(updates.Config{
			Repository:       a.config.GitHubRepository,
			Channel:           a.config.UpdateChannel,
			Interval:          a.config.UpdateInterval,
			RestartAfter:     a.config.RestartAfterUpdate,
			Version:           a.config.Version,
		})
		go updater.Run(ctx)
	}

	heartbeatInterval := a.config.HeartbeatInterval
	if heartbeatInterval <= 0 {
		heartbeatInterval = 60 * time.Second
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	a.sendHeartbeat(ctx, client, *credentials)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			a.sendHeartbeat(ctx, client, *credentials)
		}
	}
}

func (a *Agent) enroll(ctx context.Context) (*config.Credentials, error) {
	temporary, err := controlplane.New(a.config.ControlPlaneURL, nil)
	if err != nil {
		return nil, err
	}
	privateKey, csr, publicKey, err := controlplane.GenerateEnrollmentKeypair("iwebit-ztna-connector")
	if err != nil {
		return nil, fmt.Errorf("generate enrollment keypair: %w", err)
	}
	response, err := temporary.Enroll(ctx, controlplane.EnrollmentRequest{
		Token:        a.config.EnrollmentToken,
		CSRPEM:       csr,
		PublicKey:    publicKey,
		AgentVersion: a.config.Version,
	})
	if err != nil {
		return nil, err
	}
	credentials := &config.Credentials{
		ConnectorID:      response.ConnectorID,
		TenantID:         response.TenantID,
		PrivateKeyPEM:    privateKey,
		CertificatePEM:   response.CertificatePEM,
		CACertificatePEM: response.CACertificatePEM,
	}
	if err := config.WriteCredentials(a.config.CredentialsPath, *credentials); err != nil {
		return nil, fmt.Errorf("persist connector credentials: %w", err)
	}
	log.Printf("enrolled connector %s for tenant %s", credentials.ConnectorID, credentials.TenantID)
	return credentials, nil
}

func (a *Agent) sendHeartbeat(ctx context.Context, client *controlplane.Client, credentials config.Credentials) {
	response, err := client.Heartbeat(ctx, controlplane.HeartbeatRequest{
		ConnectorID:  credentials.ConnectorID,
		TenantID:     credentials.TenantID,
		AgentVersion: a.config.Version,
		Platform:     runtime.GOOS + "/" + runtime.GOARCH,
	})
	if err != nil {
		log.Printf("heartbeat failed: %v", err)
		return
	}
	log.Printf("connector=%s status=%s public_ip=%s transport=%s revision=%d",
		credentials.ConnectorID, response.Status, response.ObservedPublicIP,
		response.Transport, response.EndpointRevision)
}
