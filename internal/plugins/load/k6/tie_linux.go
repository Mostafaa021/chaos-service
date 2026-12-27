package k6

import (
	"os"
	"syscall"
)

// untilParentDies makes the system kill k6 when the thread that started it ends.
func untilParentDies() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

func tie(*os.Process) error { return nil }
