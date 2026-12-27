//go:build !linux

package cli

import (
	"errors"
	"os"
)

// Values are only ever asked for on the server, which runs Linux.

func isTerminal(*os.File) bool { return false }

func readHidden(string) (string, error) {
	return "", errors.New("asking for values works only on the server")
}
