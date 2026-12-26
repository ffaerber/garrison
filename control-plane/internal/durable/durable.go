// Package durable writes files that must be whole after a power loss.
//
// Writing a new file and renaming it over the old one is not enough: XFS,
// which Talos has below /var, may keep the new name and not the content, so
// a machine that lost its power came back with empty files, and the deployer
// with them deployed nothing any more. ext4 writes the content first by
// itself, which had hidden it.
package durable

import (
	"errors"
	"os"
	"path/filepath"
)

// Write puts data into file, in place of what is there: after it, or after
// a power loss at any moment, the file is the old one or the new one.
func Write(file string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(file)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(file)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	// The name too.
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
