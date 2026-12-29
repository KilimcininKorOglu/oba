package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// These tests check "Age and History of Passwords" in docs/ldap-design.md.

// bindWithReason returns the result code and the message of a login.
func (c *ldapClient) bindWithReason(dn, password string) (ldap.ResultCode, string) {
	c.t.Helper()
	c.send(ldap.ApplicationBindRequest, testutil.Must((&ldap.BindRequest{
		Version: 3, Name: dn, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(password),
	}).Encode())(c.t))
	d := ber.NewBERDecoder(c.receive().Operation.Data)
	code := testutil.Must(d.ReadEnumerated())(c.t)
	testutil.Must(d.ReadOctetString())(c.t) // The matched DN
	return ldap.ResultCode(code), string(testutil.Must(d.ReadOctetString())(c.t))
}

// The user learns why the login fails, is not locked out by it, and can set a new
// password without the help of an administrator.
func TestUserWithExpiredPassword(t *testing.T) {
	const reason = "the password has expired"
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.backend.SetRateLimitConfig(true, 2, time.Hour)
	srv.backend.SetPasswordPolicy(&password.Policy{Enabled: true, MaxAge: time.Nanosecond}) // Every password is too old.

	for range 3 { // More than the failed logins that lock the account.
		code, message := connect(t, srv).bindWithReason(aliceDN, userSecret)
		testutil.Equal(t, "result", code, ldap.ResultInvalidCredentials)
		testutil.Equal(t, "message", message, reason)
	}
	_, message := connect(t, srv).bindWithReason(aliceDN, "wrong")
	testutil.Equal(t, "message for a wrong password", message, "invalid credentials")
	testutil.Equal(t, "login of the administrator", connect(t, srv).bind(rootDN, rootPW), ldap.ResultSuccess)

	c := connectTCP(t, srv)
	c.startTLS()
	testutil.Equal(t, "change", c.extended(passwordModify, passwordRequest(aliceDN, userSecret, newSecret)).code, ldap.ResultSuccess)
	testutil.Equal(t, "the client is not logged in", string(c.extended(whoAmI, nil).value), "")
	srv.backend.SetPasswordPolicy(&password.Policy{Enabled: true, MaxAge: time.Hour})
	testutil.Equal(t, "new password", connect(t, srv).bind(aliceDN, newSecret), ldap.ResultSuccess)
	testutil.Equal(t, "old password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultInvalidCredentials)
}

// A backup of a server with a policy has hashes, and the policy cannot check them. The
// restore keeps them with their age and history.
func TestLDIFKeepsTheStateOfPasswords(t *testing.T) {
	const (
		old   = "20200101000000Z#1.3.6.1.4.1.1466.115.121.1.40#52#" + presetHash
		alice = "\ndn: " + aliceDN + "\nobjectClass: inetOrgPerson\ncn: Alice\nsn: Smith\nuserPassword: " + presetHash + "\n"
	)
	cfg := directoryConfig()
	cfg.Security.PasswordPolicy.Enabled = true
	cfg.Security.PasswordPolicy.MaxAge = 90 * 24 * time.Hour
	cfg.Security.PasswordPolicy.HistoryCount = 2

	restore := func(state string) error {
		cfg.Storage.DataDir = filepath.Join(t.TempDir(), "new")
		file := filepath.Join(t.TempDir(), "data.ldif")
		testutil.NoError(t, os.WriteFile(file, []byte(topRecord+userRecord+alice+state), 0o600))
		_, err := importLDIF(cfg, file, backup.LDIFOptions{})
		return err
	}
	for name, state := range map[string]string{
		"plain text in the history": "pwdHistory: 20200101000000Z#1.3.6.1.4.1.1466.115.121.1.40#5#plain\n",
		"wrong length":              "pwdHistory: 20200101000000Z#1.3.6.1.4.1.1466.115.121.1.40#7#" + presetHash + "\n",
		"two times":                 "pwdChangedTime: 20200101000000Z\npwdChangedTime: 20210101000000Z\n",
	} {
		if err := restore(state); !errors.Is(err, backend.ErrInvalidValue) {
			t.Errorf("%s: error = %v, want %v", name, err, backend.ErrInvalidValue)
		}
	}

	for name, tt := range map[string]struct {
		state   string
		history []string
		login   error
	}{
		"with a state":    {"pwdChangedTime: 20200102000000Z\npwdHistory: " + old + "\n", []string{old}, backend.ErrPasswordExpired},
		"without a state": {"", []string{}, nil},
	} {
		testutil.NoError(t, restore(tt.state))
		srv := testutil.Must(newOfflineServer(cfg, cfg.Storage.DataDir))(t)
		if err := srv.backend.Bind(aliceDN, "123"); !errors.Is(err, tt.login) {
			t.Errorf("%s: login = %v, want %v", name, err, tt.login)
		}
		if got := storedAttribute(t, srv, aliceDN, "pwdHistory"); !slices.Equal(got, tt.history) {
			t.Errorf("%s: history = %q, want %q", name, got, tt.history)
		}
		testutil.Equal(t, name+": time", len(storedAttribute(t, srv, aliceDN, "pwdChangedTime")), 1)
		testutil.NoError(t, srv.discard())
	}
}
