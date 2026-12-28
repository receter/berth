//go:build !linux

package cli

import "errors"

var errServerOnly = errors.New(`this command works only on the server, which runs Linux. On a dev machine, use "berth check"`)

func runWorker() error { return errServerOnly }

func runSetup(string, []string) error { return errServerOnly }

func runMcp(string) error { return errServerOnly }
