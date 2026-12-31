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
	"os/user"
	"strconv"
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
	store          *state.Store
	projectsDir    string          // holds one folder per deployment
	keysPath       string          // the authorized_keys file of berth-mcp
	deployKeysPath string          // the authorized_keys file of berth-deploy
	ctx            context.Context // cancelled when the worker stops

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
	// Setup creates the state folder, the users and their group, and
	// systemd creates the folder of the socket.
	store, err := state.Open(config.StateDir)
	if err != nil {
		return err
	}
	if n, err := store.FailInterrupted(); err != nil {
		return err
	} else if n > 0 {
		log.Printf("marked %d interrupted deploy(s) as failed", n)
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
	// Root, and the group that berth-mcp and berth-deploy are members of,
	// so that they can connect. Who connected decides what they may do;
	// see callerOf.
	group, err := user.LookupGroup(config.Group)
	if err != nil {
		return fmt.Errorf("%w; \"berth setup\" creates it", err)
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	if err := errors.Join(os.Chown(config.Socket, 0, gid), os.Chmod(config.Socket, 0o660)); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	w := &Worker{
		store: store, projectsDir: config.ProjectsDir, ctx: ctx, busy: map[string]bool{},
		keysPath: config.McpAuthorizedKeys, deployKeysPath: config.DeployAuthorizedKeys,
	}
	srv := &http.Server{
		Handler:           w.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		// Requests share the worker's context, so stopping the worker stops
		// their commands, and a half-finished create undoes itself.
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if who, ok := callerOf(c); ok {
				return withCaller(ctx, who)
			}
			return ctx
		},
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

// caller is who sent a request. The worker reads it from the socket, so a
// caller cannot claim to be someone else.
type caller struct {
	source string // for the audit log
	admin  bool   // root on the server; may use every action
	// A remote-deploy key: may start a deploy and follow it, nothing else.
	deployOnly bool
}

// access says who may use an action. Each level includes the ones before it.
type access int

const (
	forRoot         access = iota // only root on the server's command line
	forAgents                     // also an agent over MCP
	forRemoteDeploy               // also a remote-deploy key
)

// may tells whether the caller may use an action of the given level, and
// if not, why.
func (c caller) may(level access) error {
	switch {
	case c.admin, level == forRemoteDeploy, level == forAgents && !c.deployOnly:
		return nil
	case c.deployOnly:
		return errors.New("a remote-deploy key can only deploy")
	}
	return errors.New("this action is only available on the server's command line")
}

type callerKey struct{}

func withCaller(ctx context.Context, c caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// isAdmin tells whether a request comes from root on the command line.
// Anything else is an agent, and gets the narrower rules.
func isAdmin(ctx context.Context) bool {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c.admin
}

// callerOf asks the kernel which user is on the other end of a socket. Root
// is the command line. berth-mcp is the MCP server, and gets only the
// actions an agent may use. berth-deploy is a remote-deploy key, and can
// only deploy. Anyone else gets nothing.
func callerOf(c net.Conn) (caller, bool) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return caller{}, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return caller{}, false
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return caller{}, false
	}
	if cred.Uid == 0 {
		return caller{source: "cli", admin: true}, true
	}
	uid := strconv.FormatUint(uint64(cred.Uid), 10)
	if u, err := user.Lookup(config.McpUser); err == nil && u.Uid == uid {
		return caller{source: "mcp"}, true
	}
	if u, err := user.Lookup(config.DeployUser); err == nil && u.Uid == uid {
		return caller{source: "remote-deploy", deployOnly: true}, true
	}
	return caller{}, false
}

func (w *Worker) routes() http.Handler {
	mux := http.NewServeMux()
	// What a remote-deploy key may do: start a deploy and follow it. Status
	// is polled during a deploy, so it stays out of the audit log.
	route(mux, w, api.Deploy, forRemoteDeploy, true, w.deploy)
	route(mux, w, api.Status, forRemoteDeploy, false, w.status)
	// What an agent may also do over MCP. List only reads.
	route(mux, w, api.Create, forAgents, true, w.create)
	route(mux, w, api.Env, forAgents, true, w.env)
	route(mux, w, api.Logs, forAgents, true, w.logs)
	route(mux, w, api.List, forAgents, false, w.list)
	// Only on the server's command line.
	route(mux, w, api.Access, forRoot, false, w.access)
	route(mux, w, api.Remove, forRoot, true, w.remove)
	route(mux, w, api.Config, forRoot, true, w.config)
	route(mux, w, api.McpKey, forRoot, true, w.mcpKey)
	route(mux, w, api.RemoteDeploy, forRoot, true, w.remoteDeploy)
	route(mux, w, api.Redirect, forRoot, true, w.redirect)
	return mux
}

func route[Req, Resp any](mux *http.ServeMux, w *Worker, action string, level access, audited bool, fn func(context.Context, Req) (Resp, error)) {
	mux.HandleFunc("POST /v1/"+action, func(rw http.ResponseWriter, r *http.Request) {
		who, known := r.Context().Value(callerKey{}).(caller)
		if !known {
			writeJSON(rw, http.StatusForbidden, api.Error{Error: "this user may not use Berth; run the command with sudo"})
			return
		}
		if err := who.may(level); err != nil {
			w.audit(who.source, action, "-", "", err)
			writeJSON(rw, http.StatusForbidden, api.Error{Error: err.Error()})
			return
		}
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
			w.audit(who.source, action, target, detail, err)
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
	case api.McpKeyRequest:
		switch {
		case r.Add != "":
			return "-", "add a key"
		case r.Remove != 0:
			return "-", "remove a key"
		}
		return "-", "list keys"
	case api.RemoteDeployRequest:
		switch {
		case r.Add != "":
			hostname, detail = r.Hostname, "add a remote-deploy key"
		case r.Remove != 0:
			return "-", "remove a key"
		default:
			return "-", "list keys"
		}
	case api.RedirectRequest:
		hostname = r.Hostname
		if h, err := ids.ParseHostname(r.Add); err == nil {
			detail = "add " + h.String()
		} else if h, err := ids.ParseHostname(r.Remove); err == nil {
			detail = "remove " + h.String()
		}
	case api.ConfigRequest:
		if r.Key == "default_domain" || r.Key == "allowed_owners" {
			return "-", "set " + r.Key
		}
		return "-", ""
	}
	if h, err := ids.ParseHostname(hostname); err == nil {
		return h.String(), detail
	}
	return "(invalid)", detail
}

// audit records an action in the audit log and in the journal.
func (w *Worker) audit(source, action, target, detail string, err error) {
	result := "ok"
	if err != nil {
		result = "failed"
		detail = strings.TrimSpace(detail + " error: " + err.Error())
	}
	log.Printf("%s %s %s: %s %s", source, action, target, result, strings.ReplaceAll(detail, "\n", " | "))
	if auditErr := w.store.Audit(source, action, target, result, detail); auditErr != nil {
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
	// The hostnames that redirect to this one.
	redirects []ids.Hostname
}

// deployment validates a hostname and loads its deployment.
func (w *Worker) deployment(raw string) (deployment, error) {
	host, err := ids.ParseHostname(raw)
	if err != nil {
		return deployment{}, userError{err.Error()}
	}
	d, err := w.load(host)
	if errors.Is(err, state.ErrNotFound) {
		return deployment{}, userErr("there is no deployment at %s", host)
	}
	return d, err
}

// load returns the deployment at a hostname, or state.ErrNotFound.
func (w *Worker) load(host ids.Hostname) (deployment, error) {
	saved, err := w.store.Deployment(host.String())
	if err != nil {
		return deployment{}, err
	}
	d := deployment{Deployment: saved, host: host}
	var err1, err2, err3 error
	d.repo, err1 = ids.ParseRepo(saved.Repo)
	d.branch, err2 = ids.ParseBranch(saved.Branch)
	d.project, err3 = ids.ParseProject(saved.Project)
	for _, r := range saved.Redirects {
		h, err := ids.ParseHostname(r)
		if err != nil {
			err3 = errors.Join(err3, err)
		}
		d.redirects = append(d.redirects, h)
	}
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
