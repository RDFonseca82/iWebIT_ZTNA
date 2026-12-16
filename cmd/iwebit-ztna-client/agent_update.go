package main

import (
	"context"
	"strings"
	"sync"
)

type agentUpdateStatus struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	Available     bool   `json:"available"`
	Message       string `json:"message"`
}

var (
	agentVersionValue = "dev"
	agentUpdateMu sync.RWMutex
	agentUpdateSnapshot = agentUpdateStatus{CurrentVersion: "dev", Message: "A verificar atualizações…"}
	agentUpdateInstall func(context.Context) (bool, error)
)

func setAgentVersion(value string) {
	agentUpdateMu.Lock()
	defer agentUpdateMu.Unlock()
	agentVersionValue = strings.TrimSpace(value)
	if agentVersionValue == "" { agentVersionValue = "dev" }
	agentUpdateSnapshot.CurrentVersion = agentVersionValue
}

func setAgentUpdateSnapshot(status agentUpdateStatus) {
	agentUpdateMu.Lock()
	defer agentUpdateMu.Unlock()
	if status.CurrentVersion == "" { status.CurrentVersion = agentVersionValue }
	agentUpdateSnapshot = status
}

func agentUpdateSnapshotValue() agentUpdateStatus {
	agentUpdateMu.RLock()
	defer agentUpdateMu.RUnlock()
	status := agentUpdateSnapshot
	if status.CurrentVersion == "" { status.CurrentVersion = agentVersionValue }
	return status
}

func setAgentUpdateInstallHandler(handler func(context.Context) (bool, error)) {
	agentUpdateMu.Lock()
	defer agentUpdateMu.Unlock()
	agentUpdateInstall = handler
}

