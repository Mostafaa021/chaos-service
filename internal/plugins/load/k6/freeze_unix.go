//go:build unix

package k6

import (
	"os"
	"syscall"
)

// freeze stops a process from running. Its connections stay open.
func freeze(p *os.Process) bool { return p.Signal(syscall.SIGSTOP) == nil }
