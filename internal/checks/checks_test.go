package checks

import (
	"strings"
	"testing"
)

// The JSON below has the shape that "docker compose config --format json"
// prints. good is the pattern from the spec, resolved with APP_PORT=20000.
const good = `{
  "name": "troopers",
  "services": {
    "app": {
      "build": {"context": "/srv/berth/troopers/repo", "dockerfile": "Dockerfile"},
      "environment": {"SESSION_SECRET": "s3cr3t-value-that-must-not-leak"},
      "networks": {"default": null},
      "ports": [{"mode": "ingress", "host_ip": "127.0.0.1", "target": 3000, "published": "20000", "protocol": "tcp"}],
      "restart": "unless-stopped",
      "volumes": [{"type": "volume", "source": "data", "target": "/app/data", "volume": {}}]
    }
  },
  "volumes": {"data": {"name": "troopers_data"}}
}`

const ignoreEnv = ".git\nnode_modules\n.env\n"

func problems(t *testing.T, r Repo) []string {
	t.Helper()
	got, err := r.Problems()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		if strings.Contains(p, "s3cr3t") {
			t.Errorf("problem leaks a value from the config: %s", p)
		}
	}
	return got
}

func TestGoodRepoPasses(t *testing.T) {
	if got := problems(t, Repo{ComposeConfig: []byte(good), AppPort: 20000, Dockerignore: []byte(ignoreEnv)}); len(got) != 0 {
		t.Errorf("unexpected problems: %q", got)
	}
}

func TestComposeRules(t *testing.T) {
	app := func(extra string) string {
		return `"app": {"build": {"context": "."}, "restart": "unless-stopped", "ports": [{"host_ip": "127.0.0.1", "target": 3000, "published": "20000", "protocol": "tcp"}]` + extra + `}`
	}
	services := func(s ...string) string { return `{"services": {` + strings.Join(s, ",") + `}}` }

	cases := []struct {
		name   string
		config string
		want   []string // a fragment of each expected problem; empty means it passes
	}{
		{"plain app", services(app("")), nil},
		{
			"database on all interfaces",
			services(app(""), `"db": {"image": "mariadb", "restart": "always", "ports": [{"mode": "ingress", "target": 3306, "published": "3306", "protocol": "tcp"}]}`),
			[]string{`service "db" publishes container port 3306 on all network interfaces`},
		},
		{
			"explicit 0.0.0.0",
			services(app(""), `"db": {"image": "x", "restart": "always", "ports": [{"host_ip": "0.0.0.0", "target": 3306, "published": "3306"}]}`),
			[]string{`on an address other than 127.0.0.1`},
		},
		{
			"IPv6 loopback is not accepted",
			services(app(""), `"db": {"image": "x", "restart": "always", "ports": [{"host_ip": "::1", "target": 3306, "published": "3306"}]}`),
			[]string{`service "db" publishes container port 3306 on an address other than 127.0.0.1`},
		},
		{
			"random host port",
			services(app(""), `"db": {"image": "x", "restart": "always", "ports": [{"mode": "ingress", "target": 3306, "protocol": "tcp"}]}`),
			[]string{`publishes container port 3306 on all network interfaces`},
		},
		{
			"second port on 127.0.0.1 is fine",
			services(app(""), `"db": {"image": "x", "restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 3306, "published": "3306"}]}`),
			nil,
		},
		{
			"app port on all interfaces",
			`{"services": {"app": {"restart": "always", "ports": [{"target": 3000, "published": "20000", "protocol": "tcp"}]}}}`,
			[]string{`service "app" publishes container port 3000 on all network interfaces`},
		},
		{
			"hard-coded port instead of APP_PORT",
			`{"services": {"app": {"restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 3000, "published": "3000"}]}}}`,
			[]string{"exactly one published port must use APP_PORT", "found 0"},
		},
		{
			"no ports at all",
			`{"services": {"app": {"restart": "always"}}}`,
			[]string{"found 0"},
		},
		{
			"APP_PORT used twice",
			services(app(""), `"other": {"image": "x", "restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 80, "published": "20000"}]}`),
			[]string{"found 2"},
		},
		{
			"published as a number, as older Compose prints it",
			`{"services": {"app": {"restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 3000, "published": 20000}]}}}`,
			nil,
		},
		{
			"APP_PORT over UDP",
			`{"services": {"app": {"restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 3000, "published": "20000", "protocol": "udp"}]}}}`,
			[]string{"with a protocol other than TCP"},
		},
		{
			"host networking",
			services(app(`, "network_mode": "host"`)),
			[]string{`service "app" uses network_mode: host`},
		},
		{
			"missing restart policy",
			services(app(""), `"worker": {"image": "x"}`),
			[]string{`service "worker" has no restart policy`},
		},
		{
			"restart on-failure",
			services(app(""), `"worker": {"image": "x", "restart": "on-failure:3"}`),
			[]string{`service "worker" has a restart policy that does not survive a reboot`},
		},
		{
			"one-off job",
			services(app(""), `"migrate": {"image": "x", "restart": "no"}`),
			nil,
		},
		{"no services", `{"services": {}}`, []string{"defines no services"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := problems(t, Repo{ComposeConfig: []byte(c.config), AppPort: 20000, Dockerignore: []byte(ignoreEnv)})
			all := strings.Join(got, "\n")
			for _, want := range c.want {
				if !strings.Contains(all, want) {
					t.Errorf("missing %q in:\n%s", want, all)
				}
			}
			if len(c.want) == 0 && len(got) != 0 {
				t.Errorf("unexpected problems:\n%s", all)
			}
			if len(c.want) > 0 && len(got) != 1 {
				t.Errorf("want exactly one problem, got %d:\n%s", len(got), all)
			}
		})
	}
}

func TestEnvFileRules(t *testing.T) {
	base := Repo{ComposeConfig: []byte(good), AppPort: 20000, Dockerignore: []byte(ignoreEnv)}

	tracked := base
	tracked.EnvTracked = true
	if got := problems(t, tracked); len(got) != 1 || !strings.Contains(got[0], ".env is committed to git") {
		t.Errorf("tracked .env: %q", got)
	}

	noIgnore := base
	noIgnore.Dockerignore = nil
	if got := problems(t, noIgnore); len(got) != 1 || !strings.Contains(got[0], ".dockerignore must list .env") {
		t.Errorf("missing .dockerignore: %q", got)
	}

	// A project that builds nothing has no image for .env to end up in.
	imageOnly := Repo{
		ComposeConfig: []byte(`{"services": {"app": {"image": "x", "build": null, "restart": "always", "ports": [{"host_ip": "127.0.0.1", "target": 3000, "published": "20000"}]}}}`),
		AppPort:       20000,
	}
	if got := problems(t, imageOnly); len(got) != 0 {
		t.Errorf("image-only project: %q", got)
	}
}

func TestUnreadableConfig(t *testing.T) {
	_, err := Repo{ComposeConfig: []byte(`{"services": "s3cr3t`), AppPort: 20000}.Problems()
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("err = %v; want an error that does not quote the config", err)
	}
}

func TestDockerignoreExcludesEnv(t *testing.T) {
	yes := []string{
		".env", ".env\n", "node_modules\n.env\n.git", "  .env  ", "/.env", "./.env",
		".env*", "*.env", ".e?v", "**/.env", "*", "**", "*\n!src\n!package.json",
		"!.env\n.env", ".env\r\n",
	}
	no := []string{
		"", "# .env", "node_modules", ".env.local", ".env.*", "config/.env",
		".env\n!.env", "*\n!.env", "env", ".environment",
	}
	for _, s := range yes {
		if !DockerignoreExcludesEnv([]byte(s)) {
			t.Errorf("%q should exclude .env", s)
		}
	}
	for _, s := range no {
		if DockerignoreExcludesEnv([]byte(s)) {
			t.Errorf("%q should not exclude .env", s)
		}
	}
}
