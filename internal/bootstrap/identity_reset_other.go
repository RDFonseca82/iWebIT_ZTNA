//go:build !windows

package bootstrap

// ClearAgentIdentity is a no-op on components that do not persist a Windows
// desktop agent enrollment in the current user's registry.
func ClearAgentIdentity() error {
	return nil
}
