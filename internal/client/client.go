// Package client sends actions to the worker over its Unix socket. The
// command line and the MCP server both use it, so neither has a way to the
// worker that the other lacks.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"runtime"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/config"
)

// Socket is where the worker listens. Tests point it elsewhere.
var Socket = config.Socket

var httpClient = &http.Client{Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", Socket)
	},
}}

// Call sends one action to the worker and decodes its answer.
func Call[Resp any](action string, req any) (Resp, error) {
	var resp Resp
	body, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	r, err := httpClient.Post("http://berth/v1/"+action, "application/json", bytes.NewReader(body))
	if err != nil {
		return resp, explain(err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		var e api.Error
		if json.NewDecoder(r.Body).Decode(&e) != nil || e.Error == "" {
			return resp, fmt.Errorf("the worker answered with status %d", r.StatusCode)
		}
		return resp, errors.New(e.Error)
	}
	return resp, json.NewDecoder(r.Body).Decode(&resp)
}

// explain turns a failure to reach the worker into something to act on.
func explain(err error) error {
	switch {
	case runtime.GOOS != "linux":
		return errors.New(`this command works only on the server. On a dev machine, use "berth check"`)
	case errors.Is(err, fs.ErrPermission):
		return errors.New("this command needs root: run it with sudo")
	case errors.Is(err, fs.ErrNotExist):
		return errors.New(`the Berth worker is not running. On the server, see "systemctl status berth-worker"; on a dev machine, only "berth check" works`)
	}
	return fmt.Errorf("could not reach the Berth worker: %w", err)
}
