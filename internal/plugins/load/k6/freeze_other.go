//go:build !unix

package k6

import "os"

// Windows has no signal for it.
func freeze(*os.Process) bool { return false }
