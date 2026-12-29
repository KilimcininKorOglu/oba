package main

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4511, 4.2.1: after a failed bind the connection is anonymous. An
// application that checks passwords over its own connection would else let the
// next user work with the rights of the last one.
func TestFailedBindEndsTheLogin(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	for name, bindDN := range map[string]string{"wrong password": bobDN, "password without a match": rootDN} {
		t.Run(name, func(t *testing.T) {
			c := connectAs(t, srv, rootDN, rootPW)
			testutil.Equal(t, "bind", c.bind(bindDN, "wrong"), ldap.ResultInvalidCredentials)
			checkRefusals(t, srv, c)
		})
	}

	// A name without a password proves no identity (RFC 4513, 5.1.2).
	c := connect(t, srv)
	testutil.Equal(t, "bind without a password", c.bind(rootDN, ""), ldap.ResultUnwillingToPerform)
	checkRefusals(t, srv, c)
}
