package updates

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (m *Manager) RunWindowsClient(ctx context.Context) {
	if runtime.GOOS != "windows" {
		return
	}
	ticker := time.NewTicker(m.config.Interval)
	defer ticker.Stop()
	m.checkWindows(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.checkWindows(ctx)
		}
	}
}

func (m *Manager) checkWindows(ctx context.Context) {
	if runtime.GOOS != "windows" || m.config.Repository == "" || m.config.Version == "dev" {
		return
	}
	latest, err := m.latestRelease(ctx)
	if err != nil || strings.TrimPrefix(latest.TagName, "v") == strings.TrimPrefix(m.config.Version, "v") {
		return
	}
	archiveAsset, checksumAsset, err := selectWindowsAssets(latest.Assets)
	if err != nil {
		return
	}
	archivePath, err := m.download(ctx, archiveAsset)
	if err != nil {
		return
	}
	defer os.Remove(archivePath)
	checksumsPath, err := m.download(ctx, checksumAsset)
	if err != nil {
		return
	}
	defer os.Remove(checksumsPath)
	expected, err := checksumFor(checksumsPath, filepath.Base(archiveAsset.Name))
	if err != nil || !verifySHA256(archivePath, expected) {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	newExecutable, err := extractWindowsClient(archivePath, executable)
	if err != nil {
		return
	}
	if err := scheduleWindowsRestart(executable, newExecutable); err == nil {
		os.Exit(0)
	}
}

func selectWindowsAssets(assets []asset) (asset, asset, error) {
	var archive, checksums asset
	for _, candidate := range assets {
		if candidate.Name == "iwebit-ztna_windows_amd64.zip" {
			archive = candidate
		}
		if candidate.Name == "checksums.txt" {
			checksums = candidate
		}
	}
	if archive.Name == "" || checksums.Name == "" {
		return asset{}, asset{}, errors.New("Windows release assets are incomplete")
	}
	return archive, checksums, nil
}

func extractWindowsClient(path, executable string) (string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	target := executable + ".new"
	var source *zip.File
	for _, candidate := range archive.File {
		if filepath.Base(candidate.Name) == "iwebit-ztna-client.exe" {
			source = candidate
			break
		}
	}
	if source == nil {
		return "", errors.New("Windows client binary is missing from release")
	}
	input, err := source.Open()
	if err != nil {
		return "", err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(output, io.LimitReader(input, 64*1024*1024)); err != nil {
		_ = output.Close()
		return "", err
	}
	if err := output.Close(); err != nil {
		return "", err
	}
	return target, nil
}

func scheduleWindowsRestart(executable, replacement string) error {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	script := fmt.Sprintf(
		"$processId=%d; while (Get-Process -Id $processId -ErrorAction SilentlyContinue) { Start-Sleep -Milliseconds 500 }; Move-Item -LiteralPath %s -Destination %s -Force; Start-Process -FilePath %s",
		os.Getpid(), quote(replacement), quote(executable), quote(executable),
	)
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script).Start()
}
