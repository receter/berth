//go:build linux

package worker

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/nginx"
	"github.com/receter/berth/internal/state"
)

// freeHostname tells whether a hostname can become a URL or a redirect: no
// deployment may be served at it or redirect it already.
func freeHostname(all []state.Deployment, host ids.Hostname) error {
	for _, d := range all {
		if d.Hostname == host.String() {
			return userErr("%s is the URL of a deployment", host)
		}
		if slices.Contains(d.Redirects, host.String()) {
			return userErr("%s redirects to %s. To use it for something else, first run: sudo berth redirect remove %s %s",
				host, d.Hostname, d.Hostname, host)
		}
	}
	return nil
}

// redirect makes another hostname redirect to a deployment, or stops one.
//
// The deployment's certificate names its redirects, so a change requests
// the certificate again. If that fails, nothing has changed: the site is
// served as before and the redirect is not saved. A deployment without a
// certificate yet only has the change saved, and its next deploy sets up
// the site with it.
func (w *Worker) redirect(ctx context.Context, req api.RedirectRequest) (api.RedirectResponse, error) {
	var none api.RedirectResponse
	if (req.Add == "") == (req.Remove == "") {
		return none, userErr("give one hostname to add or to remove")
	}
	name, err := ids.ParseHostname(req.Add + req.Remove)
	if err != nil {
		return none, userError{err.Error()}
	}
	// The lock that create holds, so that a hostname cannot become a URL
	// while it becomes a redirect. It is held while Certbot runs, which
	// can take a minute.
	w.admin.Lock()
	defer w.admin.Unlock()
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return none, err
	}
	if !w.lock(d.Hostname) {
		return none, errBusy
	}
	defer w.unlock(d.Hostname)

	has := slices.Contains(d.redirects, name)
	redirects := slices.Clone(d.redirects)
	switch {
	case req.Add != "" && has:
		return api.RedirectResponse{Redirects: d.Redirects, Live: hasCert(d.host)}, nil
	case req.Add != "":
		if err := freeHostname(w.store.Deployments(), name); err != nil {
			return none, err
		}
		// Certbot would be asked for a second certificate with that name,
		// and the site that uses the first would clash with the redirect.
		if hasCert(name) {
			return none, userErr("this server already has a certificate for %s, but Berth has no deployment for it. "+
				"If another site uses the hostname, remove its nginx config first, then the certificate with: sudo certbot delete --cert-name %s", name, name)
		}
		redirects = append(redirects, name)
		slices.SortFunc(redirects, func(a, b ids.Hostname) int { return strings.Compare(a.String(), b.String()) })
	case !has:
		return none, userErr("%s does not redirect to %s; see \"berth redirect\"", name, d.host)
	default:
		redirects = slices.DeleteFunc(redirects, func(h ids.Hostname) bool { return h == name })
	}
	saved := make([]string, len(redirects))
	for i, r := range redirects {
		saved[i] = r.String()
	}

	live := hasCert(d.host)
	if live {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		log := &tail{max: 1 << 16}
		verb := "add"
		if req.Remove != "" {
			verb = "remove"
		}
		retry := "sudo berth redirect " + verb + " " + d.host.String() + " " + name.String()
		if err := ensureSite(ctx, d, redirects, log, retry); err != nil {
			// Back to the site as it was. The certificate is unchanged.
			nginx.Install(context.WithoutCancel(ctx), nginx.SitePath(d.host), nginx.Site(d.host, d.Port, d.redirects, nil))
			if said := lastLines(log.String(), 15); said != "" {
				return none, userErr("%v\n\nThe last lines of what Certbot and nginx said:\n%s", err, said)
			}
			return none, err
		}
	}
	if err := w.store.SetRedirects(d.Hostname, saved); err != nil {
		return none, err
	}
	return api.RedirectResponse{Redirects: saved, Live: live}, nil
}
