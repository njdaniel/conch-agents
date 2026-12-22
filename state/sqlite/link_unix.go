//go:build unix

package sqlite

import (
	"os"
	"syscall"
)

// oneName reports whether the file has no other hard link. SQLite names its
// journal after the path, so after a crash another name would miss it.
func oneName(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}
