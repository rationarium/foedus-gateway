package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/rationarium/foedus-gateway/internal/account"
)

// command runs an operator command.
func (a *app) command(name string, args []string) error {
	return a.runCommand(os.Stdout, name, args)
}

func (a *app) runCommand(w io.Writer, name string, args []string) error {
	switch name {
	case "block", "unblock":
		login, err := oneLogin(name, args)
		if err != nil {
			return err
		}
		if err := account.SetBlocked(a.store, login, name == "block"); err != nil {
			return loginErr(login, err)
		}
		fmt.Fprintf(w, "%sed %s\n", name, login)
		return nil
	case "token":
		login, err := oneLogin(name, args)
		if err != nil {
			return err
		}
		u, err := account.UserByLogin(a.store, login)
		if err != nil {
			return loginErr(login, err)
		}
		token, _, err := account.MintToken(a.store, u.ID)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, token)
		return nil
	case "users":
		rows, err := account.ListUsers(a.store)
		if err != nil {
			return err
		}
		for _, r := range rows {
			state := "ok"
			if r.Blocked {
				state = "blocked"
			}
			fmt.Fprintf(w, "%s\t%d\t%s\tlast seen %s\n", r.Login, r.GitHubID, state, r.LastSeenAt)
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", name)
	}
}

func oneLogin(name string, args []string) (string, error) {
	if len(args) != 1 || args[0] == "" {
		return "", fmt.Errorf("usage: foedus-gateway %s <login>", name)
	}
	return args[0], nil
}

func loginErr(login string, err error) error {
	if errors.Is(err, account.ErrNoUser) {
		return fmt.Errorf("no user %q: they must sign in once first", login)
	}
	return err
}
