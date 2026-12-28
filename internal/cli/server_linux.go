//go:build linux

package cli

import (
	"context"
	"os"

	"github.com/receter/berth/internal/mcpserver"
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

// runMcp serves MCP on standard input and output. SSH starts it for an
// agent; it is not typed by a person.
func runMcp(version string) error { return mcpserver.Run(context.Background(), version) }
