//go:build windows

package bootstrap

import (
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const connectorKeyEnvironment = "IWEBIT_ZTNA_CONNECTOR_KEY"
const idSyncEnvironment = "IWEBIT_ZTNA_ID_SYNC"
const agentKeyEnvironment = "IWEBIT_ZTNA_AGENT_KEY"
const agentSecretEnvironment = "IWEBIT_ZTNA_AGENT_SECRET"

func ConnectorKey() string {
	return strings.TrimSpace(os.Getenv(connectorKeyEnvironment))
}

func IdSync() string {
	if value := strings.TrimSpace(os.Getenv(idSyncEnvironment)); value != "" {
		return value
	}
	return registryValue("IdSync")
}

func AgentIdentity() (string, string) {
	key := strings.TrimSpace(os.Getenv(agentKeyEnvironment))
	secret := strings.TrimSpace(os.Getenv(agentSecretEnvironment))
	if key != "" && secret != "" {
		return key, secret
	}
	return registryValue("AgentKey"), registryValue("AgentSecret")
}

func SaveAgentIdentity(agentKey, agentSecret string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\iWebIT\ZTNA`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.SetStringValue("AgentKey", strings.TrimSpace(agentKey)); err != nil {
		return err
	}
	return key.SetStringValue("AgentSecret", strings.TrimSpace(agentSecret))
}

func registryValue(name string) string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, `Software\iWebIT\ZTNA`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		value, _, err := key.GetStringValue(name)
		key.Close()
		if err == nil {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
