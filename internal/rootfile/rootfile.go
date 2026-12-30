// Package rootfile writes the files that Berth keeps as root.
package rootfile

import "os"

// Write replaces a root-owned file in a root-owned folder. Everyone may
// read the result, whatever root's umask is. The content goes to a new file
// that is renamed over the old one, so a reader sees one or the other. The
// temporary name does not end in .conf, so nginx never loads it.
func Write(path, content string) error {
	tmp := path + ".berth-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
