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

	if out, err := run("quota", "octocat", "50"); err != nil || !strings.Contains(out, "50 a day") {
		t.Errorf("quota 50: %q %v", out, err)
	}
	if got, _ := account.UserByID(st, u.ID); got.DailyLimit != 50 {
		t.Errorf("DailyLimit = %d, want 50", got.DailyLimit)
	}
	if out, _ := run("users"); !strings.Contains(out, "50 a day") {
		t.Errorf("users lacks the limit: %q", out)
	}
	if out, err := run("quota", "octocat", "default"); err != nil || !strings.Contains(out, "10 a day") {
		t.Errorf("quota default: %q %v", out, err)
	}
	if got, _ := account.UserByID(st, u.ID); got.DailyLimit != 0 {
		t.Errorf("DailyLimit = %d, want 0", got.DailyLimit)
	}
	if out, _ := run("users"); !strings.Contains(out, "10 a day") {
		t.Errorf("users lacks the default limit: %q", out)
	}

	for _, c := range [][]string{{"quota", "octocat", "0"}, {"quota", "octocat", "10001"}, {"quota", "octocat", "-3"}, {"quota", "octocat", "many"}, {"quota", "octocat"}, {"quota", "nobody", "5"}, {"block", "nobody"}, {"token", "nobody"}, {"block"}, {"bogus"}} {
		if _, err := run(c[0], c[1:]...); err == nil {
			t.Errorf("%v: want an error", c)
		}
	}
}
