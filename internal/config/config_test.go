package config

import (
	"os"
	"path/filepath"
	"strings"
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

func TestEmailAndSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(Default), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"first@example.com", "second@example.org"} {
		if err := Set(path, "letsencrypt_email", email); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load(path)
	if err != nil || c.LetsEncryptEmail != "second@example.org" || c.ProjectsDir != "/srv/berth" {
		t.Errorf("after Set: %+v, %v", c, err)
	}
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), "letsencrypt_email") != 1 || !strings.HasPrefix(string(data), "# Berth configuration.") {
		t.Errorf("Set did not keep the file intact:\n%s", data)
	}
	// A value that would not parse is never written.
	for _, bad := range []string{"", "no-at-sign", "a@b", "-m@example.com", "a b@example.com", "a@example.com\nprojects_dir = \"/x\"", `a"b@example.com`} {
		if err := Set(path, "letsencrypt_email", bad); err == nil {
			t.Errorf("Set accepted %q", bad)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Errorf("a rejected value changed the file:\n%s", after)
	}
	if err := Set(filepath.Join(t.TempDir(), "new.toml"), "letsencrypt_email", "a@example.com"); err != nil {
		t.Errorf("Set on a missing file: %v", err)
	}
}
