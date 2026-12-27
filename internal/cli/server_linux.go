//go:build linux

package cli

import (
	"os"

	"github.com/receter/berth/internal/setup"
	"github.com/receter/berth/internal/worker"
)

func runWorker() error { return worker.Run() }

func runSetup(version string, args []string) error { return setup.Run(os.Stdout, version, args) }
