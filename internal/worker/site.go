//go:build linux

package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/nginx"
)

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func onRegisteredDomain(host ids.Hostname, domains []string) bool {
	for _, d := range domains {
		if domain, err := ids.ParseHostname(d); err == nil && host.Under(domain) {
			return true
		}
	}
	return false
}

// domain registers a domain, after checking that its wildcard record points
// to this server.
func (w *Worker) domain(ctx context.Context, req api.DomainRequest) (api.DomainResponse, error) {
	var none api.DomainResponse
	domain, err := ids.ParseHostname(req.Domain)
	if err != nil {
		return none, userErr(`invalid domain: give it as "example.com"`)
	}
	// A name nobody has created a record for only resolves through the
	// wildcard.
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return none, err
	}
	probe := "berth-check-" + hex.EncodeToString(random) + "." + domain.String()
	if err := pointsHere(ctx, probe); err != nil {
		return none, userErr("the wildcard record *.%s does not lead to this server: %v. Create a DNS record for *.%s that points to this server, wait for it to spread, and try again",
			domain, err, domain)
	}
	if err := w.db.AddDomain(domain.String()); err != nil {
		return none, err
	}
	domains, err := w.db.Domains()
	return api.DomainResponse{Domain: domain.String(), Domains: domains}, err
}

// pointsHere checks that a name resolves, and only to addresses of this
// server. One address that leads elsewhere is enough to make Let's Encrypt
// fail, typically a forgotten IPv6 record.
//
// "This server" means an address on one of its network interfaces. That
// holds where the public address is configured on the server itself, as at
// DigitalOcean, and not behind a provider's NAT.
func pointsHere(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resolved, err := net.DefaultResolver.LookupIPAddr(ctx, name)
	if err != nil || len(resolved) == 0 {
		return fmt.Errorf("%s does not resolve", name)
	}
	local, err := localAddresses()
	if err != nil {
		return err
	}
	var elsewhere []string
	for _, r := range resolved {
		if !local[r.IP.String()] {
			elsewhere = append(elsewhere, r.IP.String())
		}
	}
	if len(elsewhere) > 0 {
		mine := make([]string, 0, len(local))
		for a := range local {
			mine = append(mine, a)
		}
		sort.Strings(mine)
		sort.Strings(elsewhere)
		return fmt.Errorf("%s resolves to %s, which is not an address of this server (%s)",
			name, strings.Join(elsewhere, ", "), strings.Join(mine, ", "))
	}
	return nil
}

// localAddresses returns the public addresses on this server's interfaces.
func localAddresses() (map[string]bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	local := map[string]bool{}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.IsGlobalUnicast() && !ipnet.IP.IsPrivate() {
			local[ipnet.IP.String()] = true
		}
	}
	return local, nil
}

// setupSite makes nginx serve the project on its hostname. The first time,
// it requests a certificate: nginx serves only the Let's Encrypt challenge
// until Certbot has one. A config that nginx rejects is taken out again, so
// other sites are never affected.
func (d *deployRun) setupSite(ctx context.Context) error {
	host, err := ids.ParseHostname(d.p.Hostname)
	if err != nil {
		return err
	}
	domains, err := d.w.db.Domains()
	if err != nil {
		return err
	}
	if !onRegisteredDomain(host, domains) {
		return fmt.Errorf("the app runs, but %s is not on a registered domain, so no site was set up. Remove the project and create it again with a hostname on a registered domain; its data stays in the volumes", host)
	}
	install := func(content string) error {
		out, err := nginx.Install(ctx, nginx.SitePath(d.name), content)
		if out != "" {
			fmt.Fprintln(d.log, out)
		}
		return err
	}

	if !exists(nginx.CertPath(host)) {
		if err := install(nginx.ChallengeSite(host)); err != nil {
			return err
		}
		fmt.Fprintf(d.log, "requesting a certificate for %s\n", host)
		args := []string{
			"certonly", "--non-interactive", "--agree-tos",
			"--webroot", "--webroot-path", nginx.AcmeDir,
			"--cert-name", host.String(), "--domain", host.String(),
			// Let's Encrypt no longer sends expiry warnings, so Berth keeps
			// no contact address. Certbot's timer renews the certificates.
			"--register-unsafely-without-email",
		}
		if err := run(rootCmd(ctx, "/", "certbot", args...), d.log); err != nil {
			return errors.New("the app runs, but Let's Encrypt did not issue a certificate for " + host.String() +
				" (see the log). Berth does not try again by itself, because Let's Encrypt limits failed attempts. Fix the cause, then deploy again")
		}
	}
	return install(nginx.Site(host, d.p.Port))
}
