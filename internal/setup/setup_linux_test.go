//go:build linux

package setup

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/client"
)

// worker answers "list" on a Unix socket the way the worker does.
func worker(t *testing.T, deployments ...api.Deployment) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/"+api.List, func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(api.ListResponse{Deployments: deployments})
	})
	socket := filepath.Join(t.TempDir(), "berth.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	old := client.Socket
	client.Socket = socket
	t.Cleanup(func() {
		srv.Close()
		client.Socket = old
	})
}

// Restarting the worker stops a running deploy halfway, so setup refuses
// while one is running. Without a worker there is nothing to stop.
func TestSetupWaitsForRunningDeploys(t *testing.T) {
	// Each case has its own worker, which is closed when the case ends.
	t.Run("no worker", func(t *testing.T) {
		old := client.Socket
		client.Socket = filepath.Join(t.TempDir(), "no-worker.sock")
		defer func() { client.Socket = old }()
		if err := checkIdle(); err != nil {
			t.Error(err)
		}
	})
	t.Run("no deploy running", func(t *testing.T) {
		worker(t,
			api.Deployment{Hostname: "shop.example.com", Health: api.HealthUp},
			api.Deployment{Hostname: "new.example.com", Health: api.HealthNotDeployed},
		)
		if err := checkIdle(); err != nil {
			t.Error(err)
		}
	})
	t.Run("a deploy running", func(t *testing.T) {
		worker(t,
			api.Deployment{Hostname: "shop.example.com", Health: api.HealthUp},
			api.Deployment{Hostname: "blog.example.com", Health: api.HealthDeploying},
		)
		err := checkIdle()
		if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "blog.example.com") || strings.Contains(err.Error(), "shop.example.com") {
			t.Errorf("checkIdle = %v", err)
		}
	})
}
