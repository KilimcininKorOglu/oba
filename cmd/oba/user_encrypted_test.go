package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// userCommands runs each user command on a server with the same options.
type userCommands struct {
	t       *testing.T
	options []string
}

func (c userCommands) run(command func(*userCmdImpl, []string) int, args []string, passwords ...string) (stdout, stderr string, code int) {
	c.t.Helper()
	var out, errOut strings.Builder
	code = command(&userCmdImpl{
		stdout:         &out,
		stderr:         &errOut,
		passwordReader: &mockPasswordReader{passwords: passwords},
		openDB:         openEngine,
	}, append(args, c.options...))
	return out.String(), errOut.String(), code
}

func (c userCommands) must(command func(*userCmdImpl, []string) int, args []string, passwords ...string) string {
	c.t.Helper()
	stdout, stderr, code := c.run(command, args, passwords...)
	testutil.Equal(c.t, strings.Join(args, " ")+": "+stderr, code, 0)
	return stdout
}

// docs/operations.md: with the configuration file the user commands work on an
// encrypted database, and the server then sees their changes.
func TestUserCommandsOnEncryptedDatabase(t *testing.T) {
	site := newSite(t, "a")
	site.run(func(*LDAPServer) {}) // The first start creates the base entries.
	commands := userCommands{t, []string{"-config", site.config}}
	user := []string{"-dn", cliUserDN}
	login := func(password string) (err error) {
		site.run(func(srv *LDAPServer) { err = srv.backend.Bind(cliUserDN, password) })
		return err
	}

	commands.must((*userCmdImpl).userAddCmdImpl, append([]string{"-password"}, user...), "first-secret", "first-secret")
	testutil.NoError(t, login("first-secret"))
	commands.must((*userCmdImpl).userPasswdCmdImpl, user, "second-secret", "second-secret")
	testutil.NoError(t, login("second-secret"))

	commands.must((*userCmdImpl).userLockCmdImpl, user)
	testutil.Equal(t, "login to the locked account", login("second-secret") != nil, true)
	testutil.Equal(t, "list", strings.Contains(commands.must((*userCmdImpl).userListCmdImpl, nil), cliUserDN+" [LOCKED]"), true)
	commands.must((*userCmdImpl).userUnlockCmdImpl, user)
	testutil.NoError(t, login("second-secret"))

	commands.must((*userCmdImpl).userDeleteCmdImpl, user)
	testutil.Equal(t, "login of the deleted user", login("second-secret") != nil, true)
}

// Without the right key, or without a database, a command fails and changes no entry.
func TestUserCommandsRefuseUnreadableData(t *testing.T) {
	site, other := newSite(t, "a"), newSite(t, "b")
	entries := func() (all map[string]foundEntry) {
		site.run(func(srv *LDAPServer) { all = site.content(srv) })
		return all
	}
	before := entries()
	data := site.cfg.Storage.DataDir
	empty := t.TempDir()
	for name, options := range map[string][]string{
		"no key":         {"-data-dir", data},
		"wrong key":      {"-config", other.config, "-data-dir", data},
		"no database":    {"-config", site.config, "-data-dir", empty},
		"no such config": {"-config", filepath.Join(empty, "config.yaml"), "-data-dir", data},
	} {
		t.Run(name, func(t *testing.T) {
			for _, command := range []func(*userCmdImpl, []string) int{(*userCmdImpl).userAddCmdImpl, (*userCmdImpl).userDeleteCmdImpl} {
				stdout, stderr, code := userCommands{t, options}.run(command, []string{"-dn", cliUserDN})
				testutil.Equal(t, "exit code", code, 1)
				testutil.Equal(t, "stdout", stdout, "")
				testutil.Equal(t, "has a reason", stderr != "", true)
			}
			testutil.Equal(t, "files in the empty directory", len(testutil.Must(os.ReadDir(empty))(t)), 0)
			if after := entries(); !reflect.DeepEqual(after, before) {
				t.Errorf("entries after the refusal = %v, want %v", after, before)
			}
		})
	}
}
