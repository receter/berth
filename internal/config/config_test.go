package config

import (
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte(Default))
	if err != nil || c.ProjectsDir != "/srv/berth" {
		t.Errorf("Default: %+v, %v", c, err)
	}
	c, err = Parse([]byte("# comment\n\n  projects_dir   =   \"/data/apps\"  \n"))
	if err != nil || c.ProjectsDir != "/data/apps" {
		t.Errorf("custom: %+v, %v", c, err)
	}
	if c, err = Parse(nil); err != nil || c.ProjectsDir != "/srv/berth" {
		t.Errorf("empty: %+v, %v", c, err)
	}
	for _, bad := range []string{
		`projects_dir = /srv/berth`, `projects_dir = "relative"`, `projects_dir = "/srv/berth/"`,
		`projects_dir = "/srv/../etc"`, `projects_dir = "/"`, `projects_dir = "/a\"b"`,
		`projects_dir`, `unknown = "x"`, `projects_dir = "/a" # comment`, `[section]`,
	} {
		if c, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) = %+v; want an error", bad, c)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil || c.ProjectsDir != "/srv/berth" {
		t.Errorf("Load: %+v, %v", c, err)
	}
}
