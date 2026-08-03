//go:build !unix

package ear

import "os/exec"

// applyProcessGroup is a no-op off Unix: process-group semantics differ, so the
// command runs in the default group and the single process is killed on cancel.
func applyProcessGroup(*exec.Cmd) {}

// killProcessGroup kills the single process off Unix.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process != nil {
		return cmd.Process.Kill()
	}
	return nil
}
