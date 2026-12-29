//go:build !windows

package cpa

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
