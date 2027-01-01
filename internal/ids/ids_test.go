package ids

import (
	"strings"
	"testing"
)

func TestParseHostname(t *testing.T) {
	good := []string{
		"troopers.spacequests.io", "spacequests.io", "a.b.c.example.com",
		"my-app.example.com", "xn--bcher-kva.example", "1app.example.com",
	}
	bad := []string{
		"", "localhost", "Troopers.spacequests.io", "*.spacequests.io",
		"app..example.com", ".example.com", "example.com.", "-app.example.com",
		"app-.example.com", "app.example.com/x", "https://app.example.com",
		"app.example.com:80", "app.example.com\n", "app example.com",
		"127.0.0.1", "10.0.0.1.5", "app.example.com;", "$(id).example.com",
		"../etc", "app/../x.example.com",
		strings.Repeat("a", 64) + ".example.com",
		strings.Repeat("abcdefgh.", 30) + "com",  // longer than 253
		strings.Repeat("a", 35) + ".example.com", // 47 characters
	}
	good = append(good, strings.Repeat("a", 34)+".example.com") // 46 characters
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

func TestHostnameTooLongForNginx(t *testing.T) {
	_, err := ParseHostname(strings.Repeat("a", 39) + ".example.com")
	if err == nil || !strings.Contains(err.Error(), "51 characters") || !strings.Contains(err.Error(), "at most 46") {
		t.Errorf("a hostname of 51 characters: %v; want the length and the limit", err)
	}
}

func TestHostnameWithUnderscore(t *testing.T) {
	_, err := ParseHostname("my_app.example.com")
	if err == nil || !strings.Contains(err.Error(), `"my-app.example.com"`) || !strings.Contains(err.Error(), "Let's Encrypt") {
		t.Errorf("underscore: %v; want the reason and a suggestion", err)
	}
	// No suggestion when a hyphen would not make it valid either.
	for _, s := range []string{"_app.example.com", "my_app", "my_app.example.com;rm"} {
		if _, err := ParseHostname(s); err == nil || strings.Contains(err.Error(), "use ") {
			t.Errorf("ParseHostname(%q): %v", s, err)
		}
	}
}

func TestParseRepo(t *testing.T) {
	r, err := ParseRepo("receter/isdf")
	if err != nil || r.String() != "receter/isdf" || r.Owner() != "receter" ||
		r.SSH() != "git@github.com:receter/isdf.git" ||
		r.KeysURL() != "https://github.com/receter/isdf/settings/keys" {
		t.Errorf("ParseRepo = %q %q %q, %v", r, r.SSH(), r.KeysURL(), err)
	}
	for _, s := range []string{"My-Org/my.repo_1", "a/.github", "a/b"} {
		if r, err := ParseRepo(s); err != nil || r.String() != s {
			t.Errorf("ParseRepo(%q) = %q, %v", s, r, err)
		}
	}
	bad := []string{
		"", "isdf", "receter/", "/isdf", "receter/isdf.git", "receter/.", "receter/..",
		"receter/a/b", "git@github.com:receter/isdf.git", "https://github.com/receter/isdf",
		"receter/isdf\n", "-o/x", "receter/a b", "receter/isdf --upload-pack=id", "receter/isdf;id",
		"../x", strings.Repeat("a", 40) + "/x",
	}
	for _, s := range bad {
		if r, err := ParseRepo(s); err == nil || r.String() != "" {
			t.Errorf("ParseRepo(%q) = %q, %v; want an error", s, r, err)
		}
	}
}

func TestParseBranch(t *testing.T) {
	for _, s := range []string{"main", "dev", "feature/login", "release-1.2", "v2_fix"} {
		b, err := ParseBranch(s)
		if err != nil || b.String() != s || b.Ref() != "refs/heads/"+s {
			t.Errorf("ParseBranch(%q) = %q, %v", s, b, err)
		}
	}
	bad := []string{
		"", "-x", "--upload-pack=id", "a..b", "a//b", "a/", "/a", "a.", "a.lock", "a b",
		"a\n", "a~1", "a^", "a:b", "a?", "a*", "a[", "a\\b", "@{u}", "refs/heads/main;id",
		strings.Repeat("a", 201),
	}
	for _, s := range bad {
		if b, err := ParseBranch(s); err == nil || b.String() != "" {
			t.Errorf("ParseBranch(%q) = %q, %v; want an error", s, b, err)
		}
	}
}

func TestProject(t *testing.T) {
	h, _ := ParseHostname("isdf.spacequests.io")
	if got := ProjectFor(h, 1).String(); got != "isdf-spacequests-io" {
		t.Errorf("ProjectFor = %q", got)
	}
	if got := ProjectFor(h, 2).String(); got != "isdf-spacequests-io-2" {
		t.Errorf("ProjectFor(2) = %q", got)
	}
	// Whatever a hostname produces is a name Compose accepts.
	long, err := ParseHostname(strings.Repeat("abcdefgh.", 3) + "abcdefg.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []Project{ProjectFor(h, 1), ProjectFor(h, 12), ProjectFor(long, 999)} {
		if back, err := ParseProject(p.String()); err != nil || back != p {
			t.Errorf("ProjectFor made %q, which ParseProject refuses: %v", p, err)
		}
	}
	for _, s := range []string{"", "-x", "A", "a.b", "a_b", "a b", "a/b", "a\n", "--volumes"} {
		if p, err := ParseProject(s); err == nil || p.String() != "" {
			t.Errorf("ParseProject(%q) = %q, %v; want an error", s, p, err)
		}
	}
}

func TestValidOwner(t *testing.T) {
	for _, s := range []string{"receter", "My-Org", "a", "user-1"} {
		if !ValidOwner(s) {
			t.Errorf("ValidOwner(%q) = false", s)
		}
	}
	for _, s := range []string{"", "-org", "you/shop", "you me", "you,me", "you.me", "you\n", strings.Repeat("a", 40)} {
		if ValidOwner(s) {
			t.Errorf("ValidOwner(%q) = true", s)
		}
	}
}
