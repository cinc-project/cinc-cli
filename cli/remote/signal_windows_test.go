package remote

import (
	"os/exec"
	"testing"
)

func ownProcessGroup(*exec.Cmd) {}

func terminateGroup(*testing.T, *exec.Cmd) {}
