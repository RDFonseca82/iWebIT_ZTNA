package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type Config struct {
	ControlPlaneURL       string        \`json:"control_plane_url"\`
	EnrollmentToken       string        \`json:"enrollment_token"\`
	EnrollmentIDSync      string        \`json:"enrollment_id_sync"\`
	DataDir               string        \`json:"data_dir"\`
	CredentialsPath       string        \`json:"credentials_path"\`
	HeartbeatInterval     time.Duration \`json:"heartbeat_interval"\`
	UpdateInterval        time.Duration \`json:"update_interval"\`
	AutoUpdate            bool          \`json:"auto_update"\`
	RestartAfterUpdate    bool          \`json:"restart_after_update"\`
	GitHubRepository      string        \`json:"github_repository"\`
	UpdateChannel         string        \`json:"update_channel"\`
	Version               string        \`json:"version"\`
}

type Credentials struct {
	ConnectorID       string \`json:"connector_id,omitempty"\`
	TenantID          string \`json:"tenant_id,omitempty"\`
	ConnectorKey      string \`json:"connector_key,omitempty"\`
	IDSync            string \`json:"id_sync,omitempty"\`
	APIKey            string \`json:"api_key,omitempty"\`
	PrivateKeyPEM     string \`json:"private_key_pem,omitempty"\`
	CertificatePEM    string \`json:"certificate_pem,omitempty"\`
	CACertificatePEM  string \`json:"ca_certificate_pem,omitempty"\`
}

func Default() Config {
	return Config{
		ControlPlaneURL:    "https://portal.iwebit.pt",
		DataDir:           "/var/lib/iwebit-ztna",
		CredentialsPath:   "/var/lib/iwebit-ztna/credentials.json",
		HeartbeatInterval: 60 * time.Second,
		UpdateInterval:    6 * time.Hour,
		AutoUpdate:        true,
		RestartAfterUpdate: true,
		GitHubRepository:  "RDFonseca82/iWebIT_ZTNA",
		UpdateChannel:     "stable",
		Version:           "dev",
	}
}

func Load() (Config, error) {
	cfg := Default()
	if path := os.Getenv("IWEBIT_ZTNA_CONFIG"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, err
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, err
		}
	}

	applyString(&cfg.ControlPlaneURL, "IWEBIT_ZTNA_CONTROL_PLANE_URL")
	applyString(&cfg.EnrollmentToken, "IWEBIT_ZTNA_ENROLLMENT_TOKEN")
	applyString(&cfg.EnrollmentIDSync, "IWEBIT_ZTNA_ID_SYNC")
	applyString(&cfg.DataDir, "IWEBIT_ZTNA_DATA_DIR")
	applyString(&cfg.CredentialsPath, "IWEBIT_ZTNA_CREDENTIALS_PATH")
	applyString(&cfg.GitHubRepository, "IWEBIT_ZTNA_GITHUB_REPOSITORY")
	applyString(&cfg.UpdateChannel, "IWEBIT_ZTNA_UPDATE_CHANNEL")
	applyBool(&cfg.AutoUpdate, "IWEBIT_ZTNA_AUTO_UPDATE")
	applyBool(&cfg.RestartAfterUpdate, "IWEBIT_ZTNA_RESTART_AFTER_UPDATE")

	if cfg.DataDir == "" {
		return cfg, errors.New("data_dir cannot be empty")
	}
	if cfg.CredentialsPath == "" {
		cfg.CredentialsPath = filepath.Join(cfg.DataDir, "credentials.json")
	}
	return cfg, nil
}

func (c Config) EnsureDataDir() error {
	return os.MkdirAll(c.DataDir, 0700)
}

func ReadCredentials(path string) (*Credentials, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var credentials Credentials
	if err := json.Unmarshal(data, &credentials); err != nil {
		return nil, err
	}
	if credentials.ConnectorKey == "" || credentials.IDSync == "" || credentials.APIKey == "" {
		return nil, errors.New("credentials file is incomplete")
	}
	return &credentials, nil
}

func WriteCredentials(path string, credentials Credentials) error {
	data, err := json.MarshalIndent(credentials, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func applyString(target *string, key string) {
	if value := os.Getenv(key); value != "" {
		*target = value
	}
}

func applyBool(target *bool, key string) {
	if value := os.Getenv(key); value != "" {
		if parsed, err := strconv.ParseBool(value); err == nil {
			*target = parsed
		}
	}
}
