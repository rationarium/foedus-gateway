package main

import "fmt"

// command runs an operator command.
func (a *app) command(name string, args []string) error {
	switch name {
	case "block", "unblock", "token", "users":
		return fmt.Errorf("%s: not implemented yet", name)
	default:
		return fmt.Errorf("unknown command %q", name)
	}
}
