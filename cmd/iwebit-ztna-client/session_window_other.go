//go:build !windows

package main

import (
	"context"
	"errors"

	"github.com/RDFonseca82/iWebIT_ZTNA/internal/controlplane"
	"github.com/RDFonseca82/iWebIT_ZTNA/internal/tray"
)

func useUnifiedSessionWindow() bool { return false }

func runUnifiedSessionWindow(context.Context, *controlplane.UserClient, string, string, func(string, string, string), *bool, chan<- tray.State) error {
	return errors.New("a consola única ZTNA está disponível apenas no Windows")
}
