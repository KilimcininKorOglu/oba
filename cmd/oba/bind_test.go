package main

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// rawBind is a bind request with any version and any authentication choice.
type rawBind struct {
	version int64
	name    string
	choice  int
	// credentials are the contents of the choice.
	credentials []byte
}

func (b rawBind) Encode() ([]byte, error) {
	e := bertest.NewEncoder(64)
	e.WriteInteger(b.version)
	e.WriteOctetString([]byte(b.name))
	e.WriteTaggedValue(b.choice, b.choice == ldap.AuthSASL, b.credentials)
	return e.Bytes(), nil
}

func saslMechanism(name string) []byte {
	e := bertest.NewEncoder(16)
	e.WriteOctetString([]byte(name))
	return e.Bytes()
}

// RFC 4513, 2 and 6.3.3: without TLS the server takes no password. The answer is
// the same for every password, so it tells nothing about the account.
func TestPasswordWithoutTLS(t *testing.T) {
	cfg := directoryConfig()
	withCertificate(t)(cfg)
	cfg.Security = config.DefaultConfig().Security
	cfg.Security.RateLimit.Enabled = true
	cfg.Security.RateLimit.MaxAttempts = 1
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	t.Cleanup(func() { testutil.NoError(t, srv.discard()) })

	c := connectTCP(t, srv)
	for name, login := range map[string][2]string{
		"right password":          {rootDN, rootPW},
		"wrong password":          {rootDN, "wrong"},
		"unknown user":            {aliceDN, userSecret},
		"password without a name": {"", userSecret},
	} {
		testutil.Equal(t, name, c.bind(login[0], login[1]), ldap.ResultConfidentialityRequired)
		testutil.Equal(t, "user after "+name, string(c.extended(whoAmI, nil).value), "")
		testutil.Equal(t, "locked after "+name, srv.backend.IsAccountLocked(login[0]), false)
	}
	testutil.Equal(t, "anonymous", c.bind("", ""), ldap.ResultSuccess)

	c.startTLS()
	testutil.Equal(t, "login with TLS", c.bind(rootDN, rootPW), ldap.ResultSuccess)
}

// A bind that the server refuses for its form ends the old login (RFC 4513, 4) and
// does not count as a wrong password.
func TestRefusedBind(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), func(cfg *config.Config) {
		cfg.Security.RateLimit.Enabled = true
		cfg.Security.RateLimit.MaxAttempts = 1
	})
	secret := []byte(userSecret)
	for name, tt := range map[string]struct {
		bind rawBind
		want ldap.ResultCode
	}{
		// RFC 4511, 4.2: protocolError when the server does not support the version.
		"version 2":            {rawBind{2, aliceDN, ldap.AuthSimple, secret}, ldap.ResultProtocolError},
		"version 4":            {rawBind{4, aliceDN, ldap.AuthSimple, secret}, ldap.ResultProtocolError},
		"anonymous, version 2": {rawBind{2, "", ldap.AuthSimple, nil}, ldap.ResultProtocolError},
		// RFC 4513, 5.1.2: a name without a password is no login.
		"empty password": {rawBind{3, aliceDN, ldap.AuthSimple, nil}, ldap.ResultUnwillingToPerform},
		// RFC 4513, 5.1.3: a login with a password has a name.
		"password without a name": {rawBind{3, "", ldap.AuthSimple, secret}, ldap.ResultInvalidCredentials},
		// RFC 4511, 4.2 and 4.2.1.
		"empty SASL mechanism":   {rawBind{3, aliceDN, ldap.AuthSASL, saslMechanism("")}, ldap.ResultAuthMethodNotSupported},
		"unknown SASL mechanism": {rawBind{3, aliceDN, ldap.AuthSASL, saslMechanism("X-NONE")}, ldap.ResultAuthMethodNotSupported},
		"SASL without a name":    {rawBind{3, "", ldap.AuthSASL, saslMechanism("X-NONE")}, ldap.ResultAuthMethodNotSupported},
		"unknown choice":         {rawBind{3, aliceDN, 1, secret}, ldap.ResultAuthMethodNotSupported},
	} {
		t.Run(name, func(t *testing.T) {
			c := connectAs(t, srv, aliceDN, userSecret)
			testutil.Equal(t, "result", c.request(ldap.ApplicationBindRequest, tt.bind), tt.want)
			testutil.Equal(t, "user", string(c.extended(whoAmI, nil).value), "")
			testutil.Equal(t, "locked", srv.backend.IsAccountLocked(aliceDN), false)
		})
	}
}
