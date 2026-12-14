//go:build windows

package manifest

import (
	"fmt"
	"os"
)

// CheckOwner rejects symlinks and world-writable files. Windows ACLs are the
// real authority; the portable mode bits are the best signal Go exposes here.
func CheckOwner(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink; manifests must be regular files", path)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is group or world writable", path)
	}
	return nil
}

func isExecutable(info os.FileInfo) bool {
	return !info.IsDir()
}
