//go:build unix

package cli

import "syscall"

// executable checks access(X_OK); it never starts or opens the file.
func executable(path string) bool {
	return syscall.Access(path, 0x1) == nil
}
