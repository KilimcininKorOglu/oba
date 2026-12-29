package server

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4532, 2.2: the value is the authorization identity, and it is there and empty
// for an anonymous user. RFC 4513, 5.2.1.8: a DN has the prefix "dn:".
func TestWhoAmI(t *testing.T) {
	dispatcher := NewExtendedDispatcher()
	testutil.NoError(t, dispatcher.Register(NewWhoAmIHandler()))
	testutil.Equal(t, "operation is listed", slices.Contains(dispatcher.SupportedOIDs(), "1.3.6.1.4.1.4203.1.11.3"), true)

	for user, want := range map[string]string{
		"":                                       "",
		"uid=bob,ou=people,dc=example,dc=org":    "dn:uid=bob,ou=people,dc=example,dc=org",
		"cn=Jane Doe,ou=users,dc=example,dc=com": "dn:cn=Jane Doe,ou=users,dc=example,dc=com",
		"cn=test+uid=123,dc=example,dc=com":      "dn:cn=test+uid=123,dc=example,dc=com",
	} {
		for _, value := range [][]byte{nil, []byte("not expected")} {
			resp, err := dispatcher.Handle(nil, &ExtendedRequest{OID: WhoAmIOID, User: user, Value: value})
			testutil.NoError(t, err)
			testutil.Equal(t, "result", resp.Result.ResultCode, ldap.ResultSuccess)
			testutil.Equal(t, "identity", string(resp.Value), want)
			testutil.Equal(t, "value is there", resp.Value != nil, true)
		}
	}
}
