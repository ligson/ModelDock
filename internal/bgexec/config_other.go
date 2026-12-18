//go:build !windows

package bgexec

import "os/exec"

func configure(cmd *exec.Cmd) *exec.Cmd { return cmd }
