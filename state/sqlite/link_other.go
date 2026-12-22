//go:build !unix

package sqlite

import "os"

// oneName can't tell here. Open's comment asks for a file with one name.
func oneName(os.FileInfo) bool { return true }
