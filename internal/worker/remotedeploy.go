//go:build linux

package worker

import (
	"context"
	"slices"

	"github.com/receter/berth/internal/api"
)

// remoteDeploy lists the SSH keys that may deploy from outside, such as from
// a GitHub workflow, after adding or removing one.
func (w *Worker) remoteDeploy(ctx context.Context, req api.RemoteDeployRequest) (api.RemoteDeployResponse, error) {
	var none api.RemoteDeployResponse
	// The lock that remove holds, so a deployment cannot go away while a
	// key is added for it.
	w.admin.Lock()
	defer w.admin.Unlock()
	host := ""
	if req.Add != "" {
		d, err := w.deployment(req.Hostname)
		if err != nil {
			return none, err
		}
		host = d.host.String()
	}
	keys, err := changeDeployKeys(w.deployKeysPath, host, req)
	if err != nil {
		return none, err
	}
	resp := api.RemoteDeployResponse{Keys: []api.RemoteDeployKey{}}
	for _, k := range keys {
		resp.Keys = append(resp.Keys, api.RemoteDeployKey{Hostname: k.host, Type: k.typ, Fingerprint: k.fingerprint(), Comment: k.comment})
	}
	return resp, nil
}

// changeDeployKeys adds a key for the deployment at host, or removes the
// key with a number. The caller has checked that host is a deployment.
func changeDeployKeys(path, host string, req api.RemoteDeployRequest) ([]sshKey, error) {
	keys, err := readKeys(path, true)
	if err != nil {
		return nil, err
	}
	switch {
	case req.Add != "":
		k, err := parsePublicKey(req.Add)
		if err != nil {
			return nil, userError{err.Error()}
		}
		k.host = host
		for _, have := range keys {
			if have.blob != k.blob {
				continue
			}
			if have.host == host {
				return keys, nil // already allowed
			}
			// sshd uses the first line that matches a key, so a second
			// line for the same key would never be reached.
			return nil, userErr("this key already deploys %s; make a key of its own for each deployment", have.host)
		}
		keys = append(keys, k)
	case req.Remove != 0:
		if req.Remove < 1 || req.Remove > len(keys) {
			return nil, userErr("there is no key number %d; see \"berth remote-deploy\"", req.Remove)
		}
		keys = append(keys[:req.Remove-1], keys[req.Remove:]...)
	default:
		return keys, nil
	}
	return keys, writeKeys(path, deployKeysHeader, keys)
}

// hasDeployKey tells whether a remote-deploy key exists for a deployment.
// Agents are told, so that they leave its deploys to the workflow.
func hasDeployKey(path, host string) bool {
	keys, _ := readKeys(path, true)
	return slices.ContainsFunc(keys, func(k sshKey) bool { return k.host == host })
}

// dropDeployKeys removes the keys of a deployment that is being removed. A
// later deployment at the same URL must not inherit them.
func dropDeployKeys(path, host string) error {
	keys, err := readKeys(path, true)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(keys), func(k sshKey) bool { return k.host == host })
	if len(kept) == len(keys) {
		return nil
	}
	return writeKeys(path, deployKeysHeader, kept)
}
