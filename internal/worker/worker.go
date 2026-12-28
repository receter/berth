//go:build linux

// Package worker is the root service. It listens on a Unix socket and carries
// out a fixed set of actions; nothing else in Berth has root.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/envfile"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/state"
)

type Worker struct {
	store      *state.Store
	configPath string
	ctx        context.Context // cancelled when the worker stops

	admin   sync.Mutex      // serializes create and remove
	mu      sync.Mutex      // guards busy
	busy    map[string]bool // hostnames with a deploy, change or removal in progress
	deploys sync.WaitGroup
}

// userError is a failure the caller can fix. Its text is safe to show.
type userError struct{ msg string }

func (e userError) Error() string { return e.msg }

func userErr(format string, args ...any) error {
	return userError{fmt.Sprintf(format, args...)}
}

var errBusy = userErr("a deploy or change is in progress for this deployment; try again when it has finished")

// Run serves the socket until the process is told to stop.
func Run() error {
	if os.Geteuid() != 0 {
		return errors.New("the worker must run as root; systemd starts it as berth-worker.service")
	}
	log.SetFlags(0) // the journal adds the time
	if _, err := config.Load(config.Path); err != nil {
		return err
	}
	if err := os.MkdirAll(config.StateDir, 0o755); err != nil {
		return err
	}
	store, err := state.Open(config.StateDir)
	if err != nil {
		return err
	}
	if n, err := store.FailInterrupted(); err != nil {
		return err
	} else if n > 0 {
		log.Printf("marked %d interrupted deploy(s) as failed", n)
	}

	if err := os.MkdirAll(config.SocketDir, 0o755); err != nil {
		return err
	}
	if c, err := net.DialTimeout("unix", config.Socket, time.Second); err == nil {
		c.Close()
		return errors.New("another worker is already listening on " + config.Socket)
	}
	os.Remove(config.Socket) // left over from a crash
	ln, err := net.Listen("unix", config.Socket)
	if err != nil {
		return err
	}
	// Root only, for now. The MCP server gets its own access in stage 4.
	if err := os.Chmod(config.Socket, 0o600); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	w := &Worker{store: store, configPath: config.Path, ctx: ctx, busy: map[string]bool{}}
	srv := &http.Server{
		Handler:           w.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		// Requests share the worker's context, so stopping the worker stops
		// their commands, and a half-finished create undoes itself.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	handlersDone := make(chan struct{})
	go func() {
		defer close(handlersDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		srv.Shutdown(shutdown) // returns once running requests have finished
	}()
	log.Printf("worker listening on %s", config.Socket)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-handlersDone
	// Running deploys see the cancelled context, stop and record a failure.
	w.deploys.Wait()
	return nil
}

func (w *Worker) routes() http.Handler {
	mux := http.NewServeMux()
	route(mux, w, api.Create, true, w.create)
	route(mux, w, api.Env, true, w.env)
	route(mux, w, api.Deploy, true, w.deploy)
	route(mux, w, api.Logs, true, w.logs)
	route(mux, w, api.Remove, true, w.remove)
	route(mux, w, api.Config, true, w.config)
	// These only read, and status is polled during a deploy, so they stay
	// out of the audit log.
	route(mux, w, api.Access, false, w.access)
	route(mux, w, api.Status, false, w.status)
	route(mux, w, api.List, false, w.list)
	return mux
}

func route[Req, Resp any](mux *http.ServeMux, w *Worker, action string, audited bool, fn func(context.Context, Req) (Resp, error)) {
	mux.HandleFunc("POST /v1/"+action, func(rw http.ResponseWriter, r *http.Request) {
		var req Req
		dec := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(rw, http.StatusBadRequest, api.Error{Error: "invalid request"})
			return
		}
		resp, err := fn(r.Context(), req)
		if audited {
			target, detail := describe(req)
			w.audit(action, target, detail, err)
		}
		if err != nil {
			status := http.StatusInternalServerError
			if errors.As(err, new(userError)) {
				status = http.StatusBadRequest
			}
			writeJSON(rw, status, api.Error{Error: err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, resp)
	})
}

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

// describe pulls the deployment and a summary out of a request for the
// audit log. The request is unvalidated, so only well-formed values are
// kept, and .env values are never included.
func describe(req any) (target, detail string) {
	hostname := ""
	switch r := req.(type) {
	case api.Target:
		hostname = r.Hostname
	case api.CreateRequest:
		hostname = r.Hostname
		if repo, err := ids.ParseRepo(r.Repo); err == nil {
			detail = repo.String()
		}
		if branch, err := ids.ParseBranch(r.Branch); err == nil {
			detail = strings.TrimSpace(detail + " " + branch.String())
		}
	case api.EnvRequest:
		hostname = r.Hostname
		var parts []string
		for _, group := range []struct {
			verb  string
			names []string
		}{{"set", envfile.Names(r.Set)}, {"generate", r.Generate}, {"unset", r.Unset}} {
			var valid []string
			for _, n := range group.names {
				if envfile.CheckName(n) == nil {
					valid = append(valid, n)
				}
			}
			if len(valid) > 0 {
				parts = append(parts, group.verb+" "+strings.Join(valid, ","))
			}
		}
		detail = strings.Join(parts, "; ")
	case api.ConfigRequest:
		if r.Key == "default_domain" || r.Key == "projects_dir" {
			return "-", "set " + r.Key
		}
		return "-", ""
	}
	if h, err := ids.ParseHostname(hostname); err == nil {
		return h.String(), detail
	}
	return "(invalid)", detail
}

// audit records an action in the audit log and in the journal. Until the MCP
// server exists, the command line is the only source.
func (w *Worker) audit(action, target, detail string, err error) {
	result := "ok"
	if err != nil {
		result = "failed"
		detail = strings.TrimSpace(detail + " error: " + err.Error())
	}
	log.Printf("%s %s: %s %s", action, target, result, strings.ReplaceAll(detail, "\n", " | "))
	if auditErr := w.store.Audit("cli", action, target, result, detail); auditErr != nil {
		log.Printf("could not write the audit log: %v", auditErr)
	}
}

// deployment is a deployment from the state file, with its fields checked
// again and turned into the types that commands and paths are built from.
type deployment struct {
	state.Deployment
	host    ids.Hostname
	repo    ids.Repo
	branch  ids.Branch
	project ids.Project
}

// deployment validates a hostname and loads its deployment.
func (w *Worker) deployment(raw string) (deployment, error) {
	host, err := ids.ParseHostname(raw)
	if err != nil {
		return deployment{}, userError{err.Error()}
	}
	saved, err := w.store.Deployment(host.String())
	if errors.Is(err, state.ErrNotFound) {
		return deployment{}, userErr("there is no deployment at %s", host)
	}
	if err != nil {
		return deployment{}, err
	}
	d := deployment{Deployment: saved, host: host}
	var err1, err2, err3 error
	d.repo, err1 = ids.ParseRepo(saved.Repo)
	d.branch, err2 = ids.ParseBranch(saved.Branch)
	d.project, err3 = ids.ParseProject(saved.Project)
	if err := errors.Join(err1, err2, err3); err != nil {
		return deployment{}, fmt.Errorf("the state file holds an invalid entry for %s: %w", host, err)
	}
	return d, nil
}

func (w *Worker) lock(hostname string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy[hostname] {
		return false
	}
	w.busy[hostname] = true
	return true
}

func (w *Worker) unlock(hostname string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.busy, hostname)
}
