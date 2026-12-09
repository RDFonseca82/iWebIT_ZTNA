//go:build !windows

package bootstrap

import (
	"os"
	"strings"
)

const connectorKeyEnvironment = "IWEBIT_ZTNA_CONNECTOR_KEY"

func ConnectorKey() string {
	return strings.TrimSpace(os.Getenv(connectorKeyEnvironment))
}
