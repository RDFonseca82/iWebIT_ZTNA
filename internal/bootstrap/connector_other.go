//go:build !windows

package bootstrap

import (
	"os"
	"strings"
)

const connectorKeyEnvironment = "IWEBIT_ZTNA_CONNECTOR_KEY"
const idSyncEnvironment = "IWEBIT_ZTNA_ID_SYNC"
const agentKeyEnvironment = "IWEBIT_ZTNA_AGENT_KEY"
const agentSecretEnvironment = "IWEBIT_ZTNA_AGENT_SECRET"

func ConnectorKey() string {
	return strings.TrimSpace(os.Getenv(connectorKeyEnvironment))
}

func IdSync() string {
	return strings.TrimSpace(os.Getenv(idSyncEnvironment))
}

func AgentIdentity() (string, string) {
	return strings.TrimSpace(os.Getenv(agentKeyEnvironment)), strings.TrimSpace(os.Getenv(agentSecretEnvironment))
}

func SaveAgentIdentity(agentKey, agentSecret string) error {
	return nil
}
