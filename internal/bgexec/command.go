// Package bgexec starts background tools without opening a Windows console.
package bgexec

import (
	"context"
	"os/exec"
)

func Command(name string, args ...string) *exec.Cmd {
	return configure(exec.Command(name, args...))
}

func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return configure(exec.CommandContext(ctx, name, args...))
}
