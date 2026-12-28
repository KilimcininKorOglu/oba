package main

import (
	"bytes"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const cliUserDN = "uid=testuser,ou=users,dc=example,dc=com"

// runUserCommand runs a user command that reads the given passwords.
func runUserCommand(t *testing.T, run func(*userCmdImpl) int, passwords ...string) (code int, stderr string) {
	t.Helper()
	var stdout, errOut bytes.Buffer
	code = run(&userCmdImpl{
		stdout:         &stdout,
		stderr:         &errOut,
		passwordReader: &mockPasswordReader{passwords: passwords},
		openDB:         openEngine,
	})
	return code, errOut.String()
}

// checkLogin starts a server on the data directory and tries both passwords.
func checkLogin(t *testing.T, dir, valid, invalid string) {
	t.Helper()
	srv := testutil.Must(newOfflineServer(config.DefaultConfig(), dir))(t)
	if err := srv.backend.Bind(cliUserDN, valid); err != nil {
		t.Errorf("login with the password of the command: %v", err)
	}
	if err := srv.backend.Bind(cliUserDN, invalid); err == nil {
		t.Errorf("login with %q succeeded", invalid)
	}
	testutil.NoError(t, srv.discard())
}

// A user logs in to the server with the password that the command set.
func TestUserCommandPasswordCanLogIn(t *testing.T) {
	dir := newDataDir(t)
	args := []string{"-dn", cliUserDN, "-data-dir", dir}

	code, stderr := runUserCommand(t, func(u *userCmdImpl) int {
		return u.userAddCmdImpl(append([]string{"-password"}, args...))
	}, "first-secret", "first-secret")
	testutil.Equal(t, "add: "+stderr, code, 0)
	checkLogin(t, dir, "first-secret", "other")

	passwd := func(u *userCmdImpl) int { return u.userPasswdCmdImpl(args) }
	code, stderr = runUserCommand(t, passwd, "second-secret", "second-secret")
	testutil.Equal(t, "passwd: "+stderr, code, 0)
	checkLogin(t, dir, "second-secret", "first-secret")

	// An empty password is refused and the old one stays valid.
	code, _ = runUserCommand(t, passwd, "", "")
	testutil.Equal(t, "passwd with an empty password", code, 1)
	checkLogin(t, dir, "second-secret", "")
}
