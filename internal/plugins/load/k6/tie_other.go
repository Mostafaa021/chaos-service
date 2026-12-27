//go:build !linux && !windows

package k6

import (
	"os"
	"syscall"
)

// Other systems have nothing for it: there k6 ends when its stages are over.
func untilParentDies() *syscall.SysProcAttr { return nil }

func tie(*os.Process) error { return nil }
