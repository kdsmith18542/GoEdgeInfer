//go:build !linux

package inference

import "os/exec"

func configureChildProcess(_ *exec.Cmd) {}

func hardenChildProcess() error { return nil }

func terminateChild(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
