package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// BinaryConfig is for a self-contained release asset, such as the dedicated
// relay.  The asset is accepted only after verifying its published SHA-256.
type BinaryConfig struct {
	Repository   string
	AssetName    string
	ServiceName  string
	TargetPath   string
	Version      string
	Interval     time.Duration
	RestartAfter bool
	Report       func(severity, eventType, message string)
}

type BinaryManager struct {
	config BinaryConfig
	http   *Manager
}

func NewBinary(cfg BinaryConfig) *BinaryManager {
	if cfg.Interval <= 0 {
		cfg.Interval = 6 * time.Hour
	}
	return &BinaryManager{config: cfg, http: New(Config{Repository: cfg.Repository, Interval: cfg.Interval, Version: cfg.Version})}
}

func (m *BinaryManager) Run(ctx context.Context) {
	ticker := time.NewTicker(m.config.Interval)
	defer ticker.Stop()
	m.Check(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Check(ctx)
		}
	}
}

func (m *BinaryManager) Check(ctx context.Context) {
	if m.config.Repository == "" || m.config.AssetName == "" || m.config.Version == "" || m.config.Version == "dev" {
		return
	}
	latest, err := m.http.latestRelease(ctx)
	if err != nil {
		m.report("warning", "relay.update_check_failed", err.Error())
		return
	}
	if strings.TrimPrefix(latest.TagName, "v") == strings.TrimPrefix(m.config.Version, "v") {
		return
	}

	var binary, checksums asset
	for _, candidate := range latest.Assets {
		if candidate.Name == m.config.AssetName {
			binary = candidate
		}
		if candidate.Name == "checksums.txt" {
			checksums = candidate
		}
	}
	if binary.Name == "" || checksums.Name == "" {
		m.report("warning", "relay.update_incomplete_release", "A release do GitHub não contém o binário ou checksums do relay.")
		return
	}
	binaryPath, err := m.http.download(ctx, binary)
	if err != nil {
		m.report("warning", "relay.update_download_failed", err.Error())
		return
	}
	defer os.Remove(binaryPath)
	checksumsPath, err := m.http.download(ctx, checksums)
	if err != nil {
		m.report("warning", "relay.update_checksum_download_failed", err.Error())
		return
	}
	defer os.Remove(checksumsPath)
	expected, err := checksumFor(checksumsPath, m.config.AssetName)
	if err != nil || !verifySHA256(binaryPath, expected) {
		m.report("error", "relay.update_checksum_failed", "A atualização do relay foi rejeitada porque o checksum não corresponde à release.")
		return
	}
	if err := replaceRunningBinary(binaryPath, m.config.TargetPath); err != nil {
		m.report("error", "relay.update_install_failed", err.Error())
		return
	}
	m.report("info", "relay.updated", "Relay atualizado para "+latest.TagName)
	if m.config.RestartAfter && m.config.ServiceName != "" {
		if err := exec.CommandContext(ctx, "systemctl", "restart", m.config.ServiceName).Run(); err != nil {
			m.report("error", "relay.update_restart_failed", err.Error())
		}
	}
}

func (m *BinaryManager) report(severity, eventType, message string) {
	if m.config.Report != nil {
		m.config.Report(severity, eventType, message)
	}
}

func replaceRunningBinary(source, target string) error {
	if target == "" {
		var err error
		target, err = os.Executable()
		if err != nil {
			return err
		}
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	temporary, err := os.CreateTemp(filepath.Dir(target), ".iwebit-ztna-relay.new-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := io.Copy(temporary, io.LimitReader(input, 64*1024*1024)); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temporaryPath, 0755); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return fmt.Errorf("replace relay binary: %w", err)
	}
	return nil
}

var _ = errors.New
