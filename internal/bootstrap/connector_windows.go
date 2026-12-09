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
	if value := strings.TrimSpace(os.Getenv(connectorKeyEnvironment)); value != "" {
		return value
	}

	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\iWebIT\ZTNA`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	value, _, err := key.GetStringValue("ConnectorKey")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}
