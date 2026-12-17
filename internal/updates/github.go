package updates

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Repository   string
	Channel      string
	Interval     time.Duration
	RestartAfter bool
	Version      string
	// Report is optional operational telemetry. It deliberately contains no
	// release payload, token or URL with credentials.
	Report func(severity, eventType, message string)
}

type Manager struct {
	config Config
	http   *http.Client
}

type release struct {
	TagName    string  `json:"tag_name"`
	Prerelease bool    `json:"prerelease"`
	Assets     []asset `json:"assets"`
}

type asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type ClientUpdateInfo struct {
	CurrentVersion string
	LatestVersion  string
	Available      bool
	AssetURL       string
}

func (m *Manager) WindowsClientUpdateInfo(ctx context.Context) (ClientUpdateInfo, error) {
	info := ClientUpdateInfo{CurrentVersion: m.config.Version}
	if m.config.Repository == "" || m.config.Version == "dev" {
		return info, errors.New("a versão ou o repositório do agente não está definido")
	}
	latest, err := m.latestRelease(ctx)
	if err != nil {
		return info, err
	}
	info.LatestVersion = latest.TagName
	info.Available = strings.TrimPrefix(latest.TagName, "v") != strings.TrimPrefix(m.config.Version, "v")
	for _, candidate := range latest.Assets {
		if candidate.Name == "iwebit-ztna_windows_amd64.zip" {
			info.AssetURL = candidate.BrowserDownloadURL
			break
		}
	}
	if info.Available && info.AssetURL == "" {
		return info, errors.New("a release mais recente não contém o pacote Windows")
	}
	return info, nil
}

func (m *Manager) InstallWindowsClient(ctx context.Context) (bool, error) {
	info, err := m.WindowsClientUpdateInfo(ctx)
	if err != nil {
		return false, err
	}
	if !info.Available {
		return false, nil
	}
	latest, err := m.latestRelease(ctx)
	if err != nil {
		return false, err
	}
	archiveAsset, checksumAsset, err := selectWindowsAssets(latest.Assets)
	if err != nil {
		return false, err
	}
	archivePath, err := m.download(ctx, archiveAsset)
	if err != nil {
		return false, err
	}
	defer os.Remove(archivePath)
	checksumsPath, err := m.download(ctx, checksumAsset)
	if err != nil {
		return false, err
	}
	defer os.Remove(checksumsPath)
	expected, err := checksumFor(checksumsPath, filepath.Base(archiveAsset.Name))
	if err != nil || !verifySHA256(archivePath, expected) {
		return false, errors.New("o checksum da atualização Windows não corresponde à release")
	}
	executable, err := os.Executable()
	if err != nil {
		return false, err
	}
	replacement, err := extractWindowsClient(archivePath, executable)
	if err == nil {
		if scheduleErr := scheduleWindowsRestart(executable, replacement); scheduleErr == nil {
			return true, nil
		} else {
			err = scheduleErr
		}
	}
	// Program Files is normally not writable by the interactive user. If the
	// verified ZIP replacement cannot be staged there, fall back to the signed
	// MSI and let Windows request elevation through msiexec.
	for _, candidate := range latest.Assets {
		if !strings.HasPrefix(candidate.Name, "iwebit-ztna_windows_amd64_") || !strings.HasSuffix(candidate.Name, ".msi") {
			continue
		}
		msiPath, downloadErr := m.download(ctx, candidate)
		if downloadErr != nil { continue }
		defer os.Remove(msiPath)
		expectedMSI, checksumErr := checksumFor(checksumsPath, filepath.Base(candidate.Name))
		if checksumErr != nil || !verifySHA256(msiPath, expectedMSI) { continue }
		// A per-machine MSI under Program Files requires elevation. Launch it
		// through PowerShell RunAs so the Windows UAC prompt is shown instead of
		// silently leaving the agent on the old version.
		psPath := strings.ReplaceAll(msiPath, "'", "''")
		psCommand := "Start-Process -FilePath 'msiexec.exe' -ArgumentList @('/i','" + psPath + "','/passive','/norestart') -Verb RunAs"
		if startErr := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psCommand).Start(); startErr == nil {
			return true, nil
		}
	}
	return false, err
}

func New(cfg Config) *Manager {
	if cfg.Interval <= 0 {
		cfg.Interval = 6 * time.Hour
	}
	return &Manager{config: cfg, http: &http.Client{Timeout: 10 * time.Minute}}
}

func (m *Manager) Run(ctx context.Context) {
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

// Check performs one verified update attempt. It is public so the systemd
// gateway update service can run the same code path without starting the
// long-running connector or depending on Portal connectivity.
func (m *Manager) Check(ctx context.Context) {
	if m.config.Repository == "" || m.config.Version == "dev" {
		m.report("warning", "gateway.update_skipped", "A versão atual da gateway não está definida; não foi efetuada atualização.")
		return
	}
	latest, err := m.latestRelease(ctx)
	if err != nil {
		m.report("warning", "gateway.update_check_failed", err.Error())
		return
	}
	if strings.TrimPrefix(latest.TagName, "v") == strings.TrimPrefix(m.config.Version, "v") {
		return
	}
	archiveAsset, checksumAsset, err := selectAssets(latest.Assets)
	if err != nil {
		m.report("warning", "gateway.update_incomplete_release", err.Error())
		return
	}
	archivePath, err := m.download(ctx, archiveAsset)
	if err != nil {
		m.report("warning", "gateway.update_download_failed", err.Error())
		return
	}
	defer os.Remove(archivePath)
	checksumsPath, err := m.download(ctx, checksumAsset)
	if err != nil {
		m.report("warning", "gateway.update_checksum_download_failed", err.Error())
		return
	}
	defer os.Remove(checksumsPath)
	expected, err := checksumFor(checksumsPath, filepath.Base(archiveAsset.Name))
	if err != nil || !verifySHA256(archivePath, expected) {
		m.report("error", "gateway.update_checksum_failed", "A atualização foi rejeitada porque o checksum não corresponde à release.")
		return
	}
	if err := installArchive(archivePath); err != nil {
		m.report("error", "gateway.update_install_failed", err.Error())
		return
	}
	m.report("info", "gateway.updated", "Gateway atualizada para "+latest.TagName)
	if m.config.RestartAfter {
		if err := exec.CommandContext(ctx, "systemctl", "restart", "iwebit-ztna").Run(); err != nil {
			m.report("error", "gateway.update_restart_failed", err.Error())
		}
	}
}

func (m *Manager) report(severity, eventType, message string) {
	if m.config.Report != nil {
		m.config.Report(severity, eventType, message)
	}
}

func (m *Manager) latestRelease(ctx context.Context) (release, error) {
	var result release
	url := "https://api.github.com/repos/" + m.config.Repository + "/releases/latest"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return result, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := m.http.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("github release lookup returned %s", response.Status)
	}
	return result, json.NewDecoder(response.Body).Decode(&result)
}

func selectAssets(assets []asset) (asset, asset, error) {
	suffix := "linux_" + runtime.GOARCH + ".tar.gz"
	var archive, checksums asset
	for _, candidate := range assets {
		if candidate.Name == "iwebit-ztna_"+suffix {
			archive = candidate
		}
		if candidate.Name == "checksums.txt" {
			checksums = candidate
		}
	}
	if archive.Name == "" || checksums.Name == "" {
		return asset{}, asset{}, errors.New("release assets are incomplete")
	}
	return archive, checksums, nil
}

func (m *Manager) download(ctx context.Context, item asset) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, item.BrowserDownloadURL, nil)
	if err != nil {
		return "", err
	}
	response, err := m.http.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download returned %s", response.Status)
	}
	file, err := os.CreateTemp("", "iwebit-ztna-update-*")
	if err != nil {
		return "", err
	}
	defer file.Close()
	if _, err := io.Copy(file, response.Body); err != nil {
		return "", err
	}
	return file.Name(), nil
}

func checksumFor(path, filename string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && filepath.Base(fields[len(fields)-1]) == filename {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", errors.New("checksum not found")
}

func verifySHA256(path, expected string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == strings.ToLower(strings.TrimSpace(expected))
}

func installArchive(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer reader.Close()
	tarReader := tar.NewReader(reader)
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(executable), ".iwebit-ztna.new-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	found := false
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(header.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return errors.New("unsafe archive path")
		}
		if header.Typeflag != tar.TypeReg || filepath.Base(clean) != "iwebit-ztna" {
			continue
		}
		if _, err := io.Copy(temp, io.LimitReader(tarReader, 64*1024*1024)); err != nil {
			return err
		}
		found = true
		break
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if !found {
		return errors.New("agent binary not found in release archive")
	}
	if err := os.Chmod(tempPath, 0755); err != nil {
		return err
	}
	return os.Rename(tempPath, executable)
}

func _unused(_ string) {
	_, _ = strconv.Atoi("0")
}
