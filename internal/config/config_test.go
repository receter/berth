package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte(Default))
	if err != nil || c.ProjectsDir != "/srv/berth" || c.DefaultDomain != "" {
		t.Errorf("Default: %+v, %v", c, err)
	}
	c, err = Parse([]byte("# comment\n\n  projects_dir   =   \"/data/apps\"  \ndefault_domain = \"spacequests.io\"\n"))
	if err != nil || c.ProjectsDir != "/data/apps" || c.DefaultDomain != "spacequests.io" {
		t.Errorf("custom: %+v, %v", c, err)
	}
	if c, err = Parse(nil); err != nil || c.ProjectsDir != "/srv/berth" {
		t.Errorf("empty: %+v, %v", c, err)
	}
	for _, bad := range []string{
		`projects_dir = /srv/berth`, `projects_dir = "relative"`, `projects_dir = "/srv/berth/"`,
		`projects_dir = "/srv/../etc"`, `projects_dir = "/"`, `projects_dir = "/a\"b"`,
		`projects_dir`, `unknown = "x"`, `projects_dir = "/a" # comment`, `[section]`,
		`default_domain = "not a domain"`, `default_domain = "*.example.com"`, `default_domain = "example"`,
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

func TestSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(Default), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"example.com", "spacequests.io"} {
		if err := Set(path, "default_domain", domain); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load(path)
	if err != nil || c.DefaultDomain != "spacequests.io" || c.ProjectsDir != "/srv/berth" {
		t.Errorf("after Set: %+v, %v", c, err)
	}
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), "default_domain =") != 1 || !strings.HasPrefix(string(data), "# Berth configuration.") ||
		!strings.Contains(string(data), "# The domain suggested") {
		t.Errorf("Set did not keep the file intact:\n%s", data)
	}
	// A value that would not parse is never written.
	for _, bad := range []string{"no domain", "a.example.com\nprojects_dir = \"/x\"", `a"b.example.com`} {
		if err := Set(path, "default_domain", bad); err == nil {
			t.Errorf("Set accepted %q", bad)
		}
	}
	if err := Set(path, "unknown", "x"); err == nil {
		t.Error("Set accepted an unknown setting")
	}
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Errorf("a rejected value changed the file:\n%s", after)
	}
	// Empty clears the setting; a missing file is created.
	if err := Set(path, "default_domain", ""); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(path); c.DefaultDomain != "" {
		t.Errorf("default_domain was not cleared: %+v", c)
	}
	fresh := filepath.Join(t.TempDir(), "new.toml")
	if err := Set(fresh, "default_domain", "example.com"); err != nil {
		t.Errorf("Set on a missing file: %v", err)
	}
}
