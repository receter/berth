//go:build linux

package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/receter/berth/internal/nginx"
)

// setupSite makes nginx serve the deployment on its hostname. The first
// time, it gets a certificate: nginx serves only the Let's Encrypt challenge
// until Certbot has one. A config that nginx rejects is taken out again, so
// other sites are never affected.
func (d *deployRun) setupSite(ctx context.Context) error {
	host := d.dep.host
	install := func(content string) error {
		out, err := nginx.Install(ctx, nginx.SitePath(host), content)
		if out != "" {
			fmt.Fprintln(d.log, out)
		}
		return err
	}

	if !exists(nginx.CertPath(host)) {
		if err := install(nginx.ChallengeSite(host)); err != nil {
			return err
		}
		certbot := func(extra ...string) error {
			args := append([]string{
				"certonly", "--non-interactive", "--agree-tos",
				// Let's Encrypt no longer sends expiry warnings, so Berth
				// keeps no contact address. Certbot's timer renews.
				"--register-unsafely-without-email",
				"--webroot", "--webroot-path", nginx.AcmeDir,
				"--cert-name", host.String(), "--domain", host.String(),
			}, extra...)
			return run(rootCmd(ctx, "/", "certbot", args...), d.log)
		}
		// A dry run asks Let's Encrypt's staging server, which checks the
		// hostname from the internet exactly as the real request will. It
		// catches wrong DNS, a closed port 80 and a stray IPv6 record, and a
		// failure there does not count against the limits of the real one.
		fmt.Fprintf(d.log, "testing that Let's Encrypt can reach %s\n", host)
		if err := certbot("--dry-run"); err != nil {
			return fmt.Errorf("the app runs, but Let's Encrypt cannot reach http://%s/ from the internet yet, so no certificate was requested. "+
				"Point the DNS record of %s to %s, and make sure the firewall allows port 80. Then run: sudo berth deploy --url %s",
				host, host, serverAddresses(), host)
		}
		fmt.Fprintf(d.log, "requesting the certificate for %s\n", host)
		if err := certbot(); err != nil {
			return errors.New("the app runs, but Let's Encrypt did not issue a certificate for " + host.String() +
				" (see the log). Berth does not try again by itself, because Let's Encrypt limits failed attempts. Fix the cause, then deploy again")
		}
	}
	return install(nginx.Site(host, d.dep.Port))
}

// serverAddresses names the public addresses on this server's network
// interfaces, for telling someone where DNS should point. Behind a
// provider's NAT the server does not know its public address.
func serverAddresses() string {
	var public []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.IsGlobalUnicast() && !ipnet.IP.IsPrivate() {
				public = append(public, ipnet.IP.String())
			}
		}
	}
	if len(public) == 0 {
		return "this server's public IP address"
	}
	sort.Strings(public)
	return "this server (" + strings.Join(public, ", ") + ")"
}
