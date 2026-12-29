package main

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

const (
	whoAmI         = "1.3.6.1.4.1.4203.1.11.3"
	passwordModify = "1.3.6.1.4.1.4203.1.11.1"
	startTLS       = "1.3.6.1.4.1.1466.20037"
	newSecret      = "Other-secret-2"
)

// withCertificate gives the server a certificate.
func withCertificate(t *testing.T) func(*config.Config) {
	t.Helper()
	cert, key := generateValidTestCert(t)
	dir := t.TempDir()
	return func(cfg *config.Config) {
		cfg.Server.TLSCert, cfg.Server.TLSKey = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
		testutil.NoError(t, os.WriteFile(cfg.Server.TLSCert, cert, 0o600))
		testutil.NoError(t, os.WriteFile(cfg.Server.TLSKey, key, 0o600))
	}
}

// connectTCP opens a connection over the network, because a TLS handshake needs
// the buffers of a real connection.
func connectTCP(t *testing.T, srv *LDAPServer) *ldapClient {
	t.Helper()
	listener := testutil.Must(net.Listen("tcp", "127.0.0.1:0"))(t)
	clientSide := testutil.Must(net.Dial("tcp", listener.Addr().String()))(t)
	serverSide := testutil.Must(listener.Accept())(t)
	testutil.NoError(t, listener.Close())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleConnection(serverSide, false)
	}()
	t.Cleanup(func() {
		testutil.Close(t, clientSide)
		<-done
	})
	return &ldapClient{t: t, conn: clientSide}
}

// extendedResult is an extended response. The value is nil when it is absent.
type extendedResult struct {
	code  ldap.ResultCode
	name  string
	value []byte
}

func (c *ldapClient) sendExtended(oid string, value []byte, controls ...ldap.Control) {
	c.t.Helper()
	e := bertest.NewEncoder(128)
	e.WriteTaggedValue(0, false, []byte(oid))
	if value != nil {
		e.WriteTaggedValue(1, false, value)
	}
	c.send(ldap.ApplicationExtendedRequest, e.Bytes(), controls...)
}

// receiveExtended returns the next extended response and skips search results.
func (c *ldapClient) receiveExtended() extendedResult {
	c.t.Helper()
	message := c.receive()
	for message.Operation.Tag == ldap.ApplicationSearchResultEntry {
		message = c.receive()
	}
	testutil.Equal(c.t, "message ID", message.MessageID, c.nextID)
	return parseExtended(c.t, message)
}

func parseExtended(t *testing.T, message *ldap.LDAPMessage) extendedResult {
	t.Helper()
	testutil.Equal(t, "operation", message.Operation.Tag, ldap.ApplicationExtendedResponse)
	d := ber.NewBERDecoder(message.Operation.Data)
	result := extendedResult{code: ldap.ResultCode(testutil.Must(d.ReadEnumerated())(t))}
	testutil.Must(d.ReadOctetString())(t)
	testutil.Must(d.ReadOctetString())(t)
	for d.Remaining() > 0 {
		tag, _, content, err := d.ReadTaggedValue()
		testutil.NoError(t, err)
		if tag == 10 {
			result.name = string(content)
		} else {
			testutil.Equal(t, "tag", tag, 11)
			result.value = content
		}
	}
	return result
}

func (c *ldapClient) extended(oid string, value []byte) extendedResult {
	c.t.Helper()
	c.sendExtended(oid, value)
	return c.receiveExtended()
}

func (c *ldapClient) startTLS() {
	c.t.Helper()
	result := c.extended(startTLS, nil)
	testutil.Equal(c.t, "StartTLS", result.code, ldap.ResultSuccess)
	testutil.Equal(c.t, "response name", result.name, startTLS)
	conn := tls.Client(c.conn, &tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- test certificate
	testutil.NoError(c.t, conn.Handshake())
	c.conn = conn
}

// passwordRequest encodes PasswdModifyRequestValue of RFC 3062. It leaves nil
// fields out.
func passwordRequest(fields ...any) []byte {
	e := bertest.NewEncoder(128)
	pos := e.BeginSequence()
	for tag, field := range fields {
		if field != nil {
			e.WriteTaggedValue(tag, false, []byte(field.(string)))
		}
	}
	e.EndSequence(pos)
	return e.Bytes()
}

func connectWithTLS(t *testing.T, srv *LDAPServer, dn, password string) *ldapClient {
	t.Helper()
	c := connectTCP(t, srv)
	c.startTLS()
	testutil.Equal(t, "login of "+dn, c.bind(dn, password), ldap.ResultSuccess)
	return c
}

func TestUserChangesOwnPassword(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	alice := connectWithTLS(t, srv, aliceDN, userSecret)
	testutil.Equal(t, "user", string(alice.extended(whoAmI, nil).value), "dn:"+aliceDN)

	result := alice.extended(passwordModify, passwordRequest(nil, userSecret, newSecret))
	testutil.Equal(t, "change", result.code, ldap.ResultSuccess)
	// RFC 3062, 2.2: no response name, and a value only for a generated password.
	if result.name != "" || result.value != nil {
		t.Errorf("response = %+v, want no name and no value", result)
	}
	testutil.Equal(t, "new password", connect(t, srv).bind(aliceDN, newSecret), ldap.ResultSuccess)
	testutil.Equal(t, "old password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultInvalidCredentials)
}

// RFC 3062, 3: without a new password the server generates one and returns it.
func TestAdministratorResetsPassword(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	root := connectWithTLS(t, srv, rootDN, rootPW)

	result := root.extended(passwordModify, passwordRequest(bobDN))
	testutil.Equal(t, "reset", result.code, ldap.ResultSuccess)
	sequence := testutil.Must(ber.NewBERDecoder(result.value).ReadSequenceContents())(t)
	tag, _, generated, err := sequence.ReadTaggedValue()
	testutil.NoError(t, err)
	testutil.Equal(t, "tag", tag, 0)
	testutil.Equal(t, "generated password", connect(t, srv).bind(bobDN, string(generated)), ldap.ResultSuccess)
	testutil.Equal(t, "old password", connect(t, srv).bind(bobDN, userSecret), ldap.ResultInvalidCredentials)

	// The new password is the text itself, also when it looks like a hash.
	const odd = "{SSHA}not a hash"
	testutil.Equal(t, "odd password", root.extended(passwordModify, passwordRequest(bobDN, nil, odd)).code, ldap.ResultSuccess)
	bob := connectWithTLS(t, srv, bobDN, odd)
	testutil.Equal(t, "back", bob.extended(passwordModify, passwordRequest(nil, odd, userSecret)).code, ldap.ResultSuccess)
	testutil.Equal(t, "last password", connect(t, srv).bind(bobDN, userSecret), ldap.ResultSuccess)
}

func TestRefusedPasswordChanges(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.backend.SetPasswordPolicy(&password.Policy{Enabled: true, MinLength: 12})
	alice := connectWithTLS(t, srv, aliceDN, userSecret)
	root := connectWithTLS(t, srv, rootDN, rootPW)
	anonymous := connectTCP(t, srv)
	anonymous.startTLS()
	stored := testutil.Must(srv.backend.GetEntry(aliceDN))(t).GetAttribute("userPassword")

	for _, tt := range []struct {
		name   string
		client *ldapClient
		value  []byte
		want   ldap.ResultCode
	}{
		{"no TLS", connectAs(t, srv, aliceDN, userSecret), passwordRequest(nil, userSecret, newSecret), ldap.ResultConfidentialityRequired},
		{"no login and no TLS", connect(t, srv), passwordRequest(aliceDN, userSecret, newSecret), ldap.ResultConfidentialityRequired},
		{"no login and no user", anonymous, passwordRequest(nil, userSecret, newSecret), ldap.ResultUnwillingToPerform},
		{"no login and no old password", anonymous, passwordRequest(aliceDN, nil, newSecret), ldap.ResultUnwillingToPerform},
		{"no login and a wrong old password", anonymous, passwordRequest(aliceDN, "wrong", newSecret), ldap.ResultInvalidCredentials},
		{"no login and an unknown user", anonymous, passwordRequest(carolDN, userSecret, newSecret), ldap.ResultInvalidCredentials},
		{"no login and a password against the policy", anonymous, passwordRequest(aliceDN, userSecret, "short"), ldap.ResultConstraintViolation},
		{"wrong old password", alice, passwordRequest(nil, "wrong", newSecret), ldap.ResultInvalidCredentials},
		{"empty old password", alice, passwordRequest(nil, "", newSecret), ldap.ResultInvalidCredentials},
		{"stored hash as the old password", alice, passwordRequest(nil, string(stored[0]), newSecret), ldap.ResultInvalidCredentials},
		{"wrong old password from the administrator", root, passwordRequest(aliceDN, "wrong", newSecret), ldap.ResultInvalidCredentials},
		{"empty new password", alice, passwordRequest(nil, userSecret, ""), ldap.ResultConstraintViolation},
		{"password against the policy", alice, passwordRequest(nil, userSecret, "short"), ldap.ResultConstraintViolation},
		{"password of another user", alice, passwordRequest(bobDN, userSecret, newSecret), ldap.ResultInsufficientAccessRights},
		{"unknown user", root, passwordRequest(carolDN, nil, newSecret), ldap.ResultNoSuchObject},
		{"name that is no DN", root, passwordRequest("alice", nil, newSecret), ldap.ResultInvalidDNSyntax},
		{"other data", alice, []byte("new password"), ldap.ResultProtocolError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.client.extended(passwordModify, tt.value)
			testutil.Equal(t, "result", result.code, tt.want)
			if result.value != nil {
				t.Errorf("value = %q, want none", result.value)
			}
			for _, dn := range []string{aliceDN, bobDN} {
				testutil.Equal(t, "login of "+dn, connect(t, srv).bind(dn, userSecret), ldap.ResultSuccess)
			}
		})
	}
}

// The answer to a wrong old password tells the same as a failed login, so it must
// count as one.
func TestWrongOldPasswordsLockTheAccount(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.backend.SetRateLimitConfig(true, 2, time.Hour)
	alice := connectWithTLS(t, srv, aliceDN, userSecret)
	for range 2 {
		testutil.Equal(t, "guess", alice.extended(passwordModify, passwordRequest(nil, "wrong", newSecret)).code, ldap.ResultInvalidCredentials)
	}
	testutil.Equal(t, "right password", alice.extended(passwordModify, passwordRequest(nil, userSecret, newSecret)).code, ldap.ResultUnwillingToPerform)
	testutil.NoError(t, srv.backend.UnlockAccount(aliceDN, rootDN))
	testutil.Equal(t, "old password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultSuccess)
}

func TestExtendedOperationsOfTheServer(t *testing.T) {
	for name, tt := range map[string]struct {
		options []func(*config.Config)
		want    []string
	}{
		"without a certificate": {nil, []string{startTransaction, endTransaction, cancelOID, passwordModify, whoAmI}},
		"with a certificate": {
			[]func(*config.Config){withCertificate(t)},
			[]string{startTransaction, endTransaction, cancelOID, startTLS, passwordModify, whoAmI},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := connect(t, newDirectoryServer(t, nil, tt.options...))
			entries, code := c.search(searchOptions{rootDSE: true, attributes: []string{"supportedExtension"}})
			testutil.Equal(t, "root DSE", code, ldap.ResultSuccess)
			if got := entries[""].attributes["supportedExtension"]; !slices.Equal(got, tt.want) {
				t.Errorf("supportedExtension = %v, want %v", got, tt.want)
			}
			// RFC 4511, 4.12: an unknown name gives protocolError.
			testutil.Equal(t, "unknown operation", c.extended("1.2.3.4", nil).code, ldap.ResultProtocolError)
			// RFC 4532, 2.2: the value for an anonymous user is there and empty.
			if user := c.extended(whoAmI, nil); user.code != ldap.ResultSuccess || user.value == nil || len(user.value) != 0 {
				t.Errorf("anonymous user = %+v, want an empty value", user)
			}
		})
	}
	c := connect(t, newDirectoryServer(t, nil))
	testutil.Equal(t, "StartTLS without a certificate", c.extended(startTLS, nil).code, ldap.ResultProtocolError)
	testutil.Equal(t, "the connection still works", c.extended(whoAmI, nil).code, ldap.ResultSuccess)
}

// RFC 4513, 3.1.1: no StartTLS on a TLS connection or while responses are due.
func TestStartTLSAtTheWrongTime(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	c := connectWithTLS(t, srv, aliceDN, userSecret)
	testutil.Equal(t, "second StartTLS", c.extended(startTLS, nil).code, ldap.ResultOperationsError)

	c = connectTCP(t, srv)
	testutil.Equal(t, "login", c.bind(aliceDN, userSecret), ldap.ResultSuccess)
	c.send(ldap.ApplicationSearchRequest, searchOptions{}.encode(), ldap.Control{OID: server.PersistentSearchOID, Criticality: true})
	testutil.Equal(t, "StartTLS in a persistent search", c.extended(startTLS, nil).code, ldap.ResultOperationsError)
	testutil.Equal(t, "user", string(c.extended(whoAmI, nil).value), "dn:"+aliceDN)
}

// Somebody on the network can add a request behind StartTLS. The server must not
// run it as if it came over TLS.
func TestRequestBeforeTheHandshakeIsNotRun(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	c := connectTCP(t, srv)
	testutil.Equal(t, "login", c.bind(rootDN, rootPW), ldap.ResultSuccess)
	c.sendExtended(startTLS, nil)
	testutil.Equal(t, "StartTLS", c.receiveExtended().code, ldap.ResultSuccess)
	c.send(ldap.ApplicationDelRequest, testutil.Must((&ldap.DeleteRequest{DN: bobDN}).Encode())(t))

	// The server ends the connection, with a TLS alert or without one.
	if _, err := io.Copy(io.Discard, c.conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection stays open")
	}
	testutil.Equal(t, "entries", len(entriesOf(t, srv)), 5)
}
