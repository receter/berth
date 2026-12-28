//go:build linux

package cli

import (
	"os"

	"github.com/receter/berth/internal/setup"
	"github.com/receter/berth/internal/worker"
)

func runWorker() error { return worker.Run() }

func runSetup(version string, args []string) error {
	if len(args) != 0 {
		return usageError("berth setup")
	}
	return setup.Run(os.Stdout, version)
}
