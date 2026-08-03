//go:build unix

package ear

import (
	"os/exec"
	"syscall"
)

// applyProcessGroup puts the command in its own process group, so a timeout can
// kill the whole tree (the command and any children it spawned) rather than
// leaving orphans behind.
func applyProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup sends SIGKILL to the command's whole process group, falling
// back to the single process when the group cannot be read.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if pgid, err := syscall.Getpgid(cmd.Process.Pid); err == nil {
		if err := syscall.Kill(-pgid, syscall.SIGKILL); err == nil {
			return nil
		}
	}
	return cmd.Process.Kill()
}
