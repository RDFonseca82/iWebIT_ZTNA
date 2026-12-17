//go:build !windows

package main

func stopExistingAgentProcesses() {}

func acquireSingleInstance() (bool, func(), <-chan struct{}, error) {
	return true, func() {}, nil, nil
}
