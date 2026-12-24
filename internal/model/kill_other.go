//go:build !unix

package model

import "os/exec"

func killGroupOnCancel(*exec.Cmd) {}

func killGroup(*exec.Cmd) {}
