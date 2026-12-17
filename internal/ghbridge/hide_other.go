//go:build !windows

package ghbridge

import "os/exec"

func hideWindow(*exec.Cmd) {}
