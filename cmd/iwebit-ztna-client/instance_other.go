//go:build !windows

package main

func acquireSingleInstance() (bool, func(), <-chan struct{}, error) {
	return true, func() {}, nil, nil
}
