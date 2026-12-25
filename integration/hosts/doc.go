// Package hosts runs the commands that change a machine (server create, node
// bootstrap and node run) against a real one, a fresh VM that start-vm.sh
// boots. The shared suite can't: its SSH server only pretends to run them.
package hosts
