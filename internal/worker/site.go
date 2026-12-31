//go:build linux

package worker

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/nginx"
)

// certbotMu lets one Certbot run at a time. Certbot locks its folder and a
// second run fails at once, which would look like a failed request.
var certbotMu sync.Mutex

// certNames returns the hostnames in the certificate that Certbot holds for
// a deployment, or nothing if there is no certificate. The certificate
// itself says what it covers, so Berth keeps no record that could differ.
// Tests change it.
var certNames = func(host ids.Hostname) ([]string, error) { return namesInCert(nginx.CertPath(host)) }

// namesInCert reads the hostnames from the first certificate in a PEM file,
// which in Certbot's fullchain.pem is the site's own.
func namesInCert(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s holds no certificate", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cert.DNSNames, nil
}

// planSite compares the hostnames a certificate covers with the ones a
// deployment needs: its own and its redirects. It returns the redirects that
// can be served now, the ones that must wait for a new certificate, and
// whether to request one. A certificate with a name too many is requested
// again as well: a hostname that no longer points here would fail its
// renewal.
func planSite(covered []string, host ids.Hostname, redirects []ids.Hostname) (live, pending []ids.Hostname, request bool) {
	for _, r := range redirects {
		if slices.Contains(covered, r.String()) {
			live = append(live, r)
		} else {
			pending = append(pending, r)
		}
	}
	hasOwn := slices.Contains(covered, host.String())
	return live, pending, !hasOwn || len(pending) > 0 || len(covered) != 1+len(live)
}

// ensureSite makes nginx serve a deployment at its hostname, and the given
// redirects with it. When the certificate does not name exactly those
// hostnames, it gets a new one: until Certbot has it, a hostname without a
// certificate answers only the Let's Encrypt challenge, and what is live
// stays live. A config that nginx rejects is taken out again, so other sites
// are never affected.
//
// retry is the command that the error of a failed request tells the reader
// to run once the cause is fixed.
func ensureSite(ctx context.Context, d deployment, redirects []ids.Hostname, log io.Writer, retry string) error {
	host := d.host
	install := func(content string) error {
		out, err := nginx.Install(ctx, nginx.SitePath(host), content)
		if out != "" {
			fmt.Fprintln(log, out)
		}
		return err
	}
	covered, err := certNames(host)
	if err != nil {
		return err
	}
	live, pending, request := planSite(covered, host, redirects)
	if !request {
		return install(nginx.Site(host, d.Port, redirects, nil))
	}

	// The hostnames Let's Encrypt has not checked for this certificate yet.
	// If the request fails, they are the likely cause.
	unchecked := pending
	if !slices.Contains(covered, host.String()) {
		if err := install(nginx.ChallengeSite(host, redirects...)); err != nil {
			return err
		}
		unchecked = append([]ids.Hostname{host}, redirects...)
	} else if err := install(nginx.Site(host, d.Port, live, pending)); err != nil {
		return err
	}
	if len(unchecked) == 0 {
		unchecked = append([]ids.Hostname{host}, redirects...)
	}
	certbot := func(extra ...string) error {
		args := []string{
			"certonly", "--non-interactive", "--agree-tos",
			// Let's Encrypt no longer sends expiry warnings, so Berth
			// keeps no contact address. Certbot's timer renews.
			"--register-unsafely-without-email",
			"--webroot", "--webroot-path", nginx.AcmeDir,
			// Replace a certificate that names other hostnames, without
			// asking.
			"--renew-with-new-domains",
			"--cert-name", host.String(), "--domain", host.String(),
		}
		for _, r := range redirects {
			args = append(args, "--domain", r.String())
		}
		certbotMu.Lock()
		defer certbotMu.Unlock()
		return run(rootCmd(ctx, "/", "certbot", append(args, extra...)...), log)
	}
	// A dry run asks Let's Encrypt's staging server, which checks the
	// hostnames from the internet exactly as the real request will. It
	// catches wrong DNS, a closed port 80 and a stray IPv6 record, and a
	// failure there does not count against the limits of the real one.
	fmt.Fprintf(log, "testing that Let's Encrypt can reach %s\n", list(unchecked, "", ""))
	if err := certbot("--dry-run"); err != nil {
		record := "record"
		if len(unchecked) > 1 {
			record = "records"
		}
		return userErr("Let's Encrypt cannot reach %s from the internet yet, so no certificate was requested. "+
			"Point the DNS %s of %s to %s, and make sure the firewall allows port 80. Then run: %s",
			list(unchecked, "http://", "/"), record, list(unchecked, "", ""), serverAddresses(), retry)
	}
	all := append([]ids.Hostname{host}, redirects...)
	fmt.Fprintf(log, "requesting the certificate for %s\n", list(all, "", ""))
	if err := certbot(); err != nil {
		return userErr("Let's Encrypt did not issue a certificate for %s. Berth does not try again by itself, "+
			"because Let's Encrypt limits failed attempts. Fix the cause, then run: %s", list(all, "", ""), retry)
	}
	return install(nginx.Site(host, d.Port, redirects, nil))
}

// list writes hostnames as "a, b and c", each between before and after.
func list(hosts []ids.Hostname, before, after string) string {
	parts := make([]string, len(hosts))
	for i, h := range hosts {
		parts[i] = before + h.String() + after
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// setupSite is the site step of a deploy. On most deploys it only rewrites
// the nginx config if Berth's template has changed.
func (d *deployRun) setupSite(ctx context.Context) error {
	err := ensureSite(ctx, d.dep, d.dep.redirects, d.log, "sudo berth deploy "+d.dep.host.String())
	var certErr userError
	if errors.As(err, &certErr) {
		return userErr("the app runs, but %s", certErr.msg)
	}
	return err
}

// serverAddresses names this server for telling someone where DNS should
// point.
func serverAddresses() string {
	public := config.PublicAddresses()
	if len(public) == 0 {
		return "this server's public IP address"
	}
	return "this server (" + strings.Join(public, ", ") + ")"
}
