//go:build windows

package inference

import "os/exec"

// subprocessIsolationSupported is false on Windows: the worker protocol passes
// pipes on file descriptors 3/4 via exec.Cmd.ExtraFiles, which Windows does not
// support.
const subprocessIsolationSupported = false

func configureChildProcess(_ *exec.Cmd) {}

func hardenChildProcess() error { return nil }

func terminateChild(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
