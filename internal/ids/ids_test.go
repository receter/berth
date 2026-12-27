package ids

import (
	"strings"
	"testing"
)

func TestParseName(t *testing.T) {
	good := []string{"ab", "troopers", "a1", "my-app", "a-", "x" + strings.Repeat("y", 23)}
	bad := []string{
		"", "a", "1app", "-app", "App", "my_app", "my app", "my.app",
		"x" + strings.Repeat("y", 24), // 25 characters
		"app\n", "app/..", "../etc", "app;rm", "äpp", "app\x00",
	}
	for _, s := range good {
		n, err := ParseName(s)
		if err != nil {
			t.Errorf("ParseName(%q) failed: %v", s, err)
		}
		if n.String() != s {
			t.Errorf("ParseName(%q).String() = %q", s, n.String())
		}
		if u := n.DeployUser(); len(u) > 32 {
			t.Errorf("deploy user %q is longer than 32 characters", u)
		}
	}
	for _, s := range bad {
		if n, err := ParseName(s); err == nil || n.String() != "" {
			t.Errorf("ParseName(%q) = %q, %v; want an error and an empty name", s, n, err)
		}
	}
}

func TestParseHostname(t *testing.T) {
	good := []string{
		"troopers.spacequests.io", "spacequests.io", "a.b.c.example.com",
		"my-app.example.com", "xn--bcher-kva.example", "1app.example.com",
	}
	bad := []string{
		"", "localhost", "Troopers.spacequests.io", "*.spacequests.io",
		"app..example.com", ".example.com", "example.com.", "-app.example.com",
		"app-.example.com", "app_1.example.com", "app.example.com/x",
		"app.example.com:80", "app.example.com\n", "app example.com",
		"127.0.0.1", "10.0.0.1.5", "app.example.com;", "$(id).example.com",
		strings.Repeat("a", 64) + ".example.com",
		strings.Repeat("abcdefgh.", 30) + "com", // longer than 253
	}
	for _, s := range good {
		if h, err := ParseHostname(s); err != nil || h.String() != s {
			t.Errorf("ParseHostname(%q) = %q, %v", s, h, err)
		}
	}
	for _, s := range bad {
		if h, err := ParseHostname(s); err == nil || h.String() != "" {
			t.Errorf("ParseHostname(%q) = %q, %v; want an error", s, h, err)
		}
	}
}

func TestParseRepo(t *testing.T) {
	good := map[string]string{
		"git@github.com:receter/troopers.git": "receter/troopers",
		"git@github.com:receter/troopers":     "receter/troopers",
		"git@github.com:My-Org/my.repo_1.git": "My-Org/my.repo_1",
		"git@github.com:a/.github":            "a/.github",
	}
	bad := []string{
		"", "receter/troopers", "https://github.com/receter/troopers.git",
		"ssh://git@github.com/receter/troopers.git",
		"git@gitlab.com:receter/troopers.git", "git@github.com.evil.io:a/b.git",
		"git@github.com:receter/troopers.git\n", "git@github.com:/troopers.git",
		"git@github.com:receter/", "git@github.com:receter/.git",
		"git@github.com:receter/..", "git@github.com:receter/a/b.git",
		"git@github.com:-o/x.git", "git@github.com:receter/a b.git",
		"-oProxyCommand=id git@github.com:a/b.git", "git@github.com:a/b.git --upload-pack=id",
		"root@github.com:a/b.git",
	}
	for s, slug := range good {
		r, err := ParseRepo(s)
		if err != nil || r.String() != s || r.Slug() != slug {
			t.Errorf("ParseRepo(%q) = %q (slug %q), %v; want slug %q", s, r, r.Slug(), err, slug)
		}
	}
	for _, s := range bad {
		if r, err := ParseRepo(s); err == nil || r.String() != "" {
			t.Errorf("ParseRepo(%q) = %q, %v; want an error", s, r, err)
		}
	}
}

func TestHostnameUnder(t *testing.T) {
	h := func(s string) Hostname {
		v, err := ParseHostname(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	domain := h("spacequests.io")
	for _, s := range []string{"spacequests.io", "troopers.spacequests.io", "a-b.spacequests.io"} {
		if !h(s).Under(domain) {
			t.Errorf("%s should be under %s", s, domain)
		}
	}
	for _, s := range []string{"a.b.spacequests.io", "spacequests.com", "evilspacequests.io", "spacequests.io.evil.com", "io.spacequests.io.x"} {
		if h(s).Under(domain) {
			t.Errorf("%s should not be under %s", s, domain)
		}
	}
	if !h("app.apps.example.com").Under(h("apps.example.com")) || h("example.com").Under(h("apps.example.com")) {
		t.Error("a registered subdomain is matched wrongly")
	}
}
