//go:build !linux && !windows

package inference

import "os/exec"

const subprocessIsolationSupported = true

func configureChildProcess(_ *exec.Cmd) {}

func hardenChildProcess() error { return nil }

func terminateChild(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
