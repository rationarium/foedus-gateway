package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/store"
)

func TestOperatorCommands(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &app{store: st}
	u, err := account.UpsertUser(st, 99, "octocat")
	if err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) (string, error) {
		var out bytes.Buffer
		err := a.runCommand(&out, name, args)
		return out.String(), err
	}

	if _, err := run("block", "octocat"); err != nil {
		t.Fatal(err)
	}
	if got, _ := account.UserByID(st, u.ID); !got.Blocked {
		t.Error("block did not block")
	}
	if out, _ := run("users"); !strings.Contains(out, "octocat") || !strings.Contains(out, "blocked") {
		t.Errorf("users: %q", out)
	}
	if _, err := run("unblock", "octocat"); err != nil {
		t.Fatal(err)
	}
	if got, _ := account.UserByID(st, u.ID); got.Blocked {
		t.Error("unblock did not unblock")
	}

	out, err := run("token", "octocat")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(out)
	if got, ok, _ := account.UserForToken(st, token); !ok || got.ID != u.ID {
		t.Errorf("minted token does not resolve: %v %+v", ok, got)
	}

	for _, c := range [][]string{{"block", "nobody"}, {"token", "nobody"}, {"block"}, {"bogus"}} {
		if _, err := run(c[0], c[1:]...); err == nil {
			t.Errorf("%v: want an error", c)
		}
	}
}
