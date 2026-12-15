//go:build windows

package bootstrap

import "golang.org/x/sys/windows/registry"

// ClearAgentIdentity removes only the local enrollment credentials. It is used
// when an administrator has permanently deleted this agent from the Portal, so
// a subsequent start can enroll it again with the configured IdSync.
func ClearAgentIdentity() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\iWebIT\ZTNA`, registry.SET_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	defer key.Close()

	for _, name := range []string{"AgentKey", "AgentSecret"} {
		if err := key.DeleteValue(name); err != nil && err != registry.ErrNotExist {
			return err
		}
	}
	return nil
}
