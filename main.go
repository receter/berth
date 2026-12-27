// Berth deploys trusted Docker Compose projects from GitHub to one server.
package main

import (
	"os"

	"github.com/receter/berth/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Main(os.Args[1:], version))
}
