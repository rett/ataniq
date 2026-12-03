//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"

	"ataniq/internal/launcher/client"
)

type devExpiryConfig struct{}

func (*managedDaemon) watchDevExpiry(context.Context) func() { return func() {} }

func (devExpiryConfig) startRefusal() string { return "" }

func (*managedDaemon) configureDevExpiry(*client.Config) {}
