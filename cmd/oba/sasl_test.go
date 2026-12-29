package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// testAuthority signs the certificates of clients.
type testAuthority struct {
	t    *testing.T
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) *testAuthority {
	t.Helper()
	key := testutil.Must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))(t)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Client CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der := testutil.Must(x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key))(t)
	return &testAuthority{t: t, cert: testutil.Must(x509.ParseCertificate(der))(t), key: key}
}

// file writes the certificate of the authority into a new file.
func (a *testAuthority) file() string {
	a.t.Helper()
	path := filepath.Join(a.t.TempDir(), "ca.pem")
	content := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
	testutil.NoError(a.t, os.WriteFile(path, content, 0o600))
	return path
}

// namePart is one part of a subject, such as DC=example.
type subjectPart struct {
	oid   string
	value any
}

const (
	oidDC  = "0.9.2342.19200300.100.1.25"
	oidUID = "0.9.2342.19200300.100.1.1"
	oidOU  = "2.5.4.11"
	oidCN  = "2.5.4.3"
)

// userSubject is the subject of a user below ou=users, from the top down.
func userSubject(uid string) []subjectPart {
	ia5 := func(text string) asn1.RawValue { return asn1.RawValue{Tag: asn1.TagIA5String, Bytes: []byte(text)} }
	return []subjectPart{{oidDC, ia5("com")}, {oidDC, ia5("Example")}, {oidOU, "Users"}, {oidUID, uid}}
}

func encodeSubject(t *testing.T, parts []subjectPart) []byte {
	t.Helper()
	names := pkix.RDNSequence{}
	for _, part := range parts {
		var oid asn1.ObjectIdentifier
		for number := range strings.SplitSeq(part.oid, ".") {
			var arc int
			testutil.Must(fmt.Sscan(number, &arc))(t)
			oid = append(oid, arc)
		}
		names = append(names, pkix.RelativeDistinguishedNameSET{{Type: oid, Value: part.value}})
	}
	return testutil.Must(asn1.Marshal(names))(t)
}

// issue returns a certificate with this subject. Change can alter it.
func (a *testAuthority) issue(subject []subjectPart, change func(*x509.Certificate)) *tls.Certificate {
	a.t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), RawSubject: encodeSubject(a.t, subject),
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if change != nil {
		change(template)
	}
	key := testutil.Must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))(a.t)
	der := testutil.Must(x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key))(a.t)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func withClientCA(t *testing.T, authority *testAuthority) func(*config.Config) {
	t.Helper()
	certificate, path := withCertificate(t), authority.file()
	return func(cfg *config.Config) {
		certificate(cfg)
		cfg.Server.TLSClientCA = path
	}
}

// tlsClient is the configuration of a client that sends the certificate, whatever
// authorities the server names. Nil sends none.
func tlsClient(cert *tls.Certificate) *tls.Config {
	if cert == nil {
		cert = &tls.Certificate{}
	}
	return &tls.Config{ // #nosec G402 -- test certificate
		InsecureSkipVerify:   true,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil },
	}
}

// upgrade starts TLS with StartTLS.
func upgrade(t *testing.T, srv *LDAPServer, cert *tls.Certificate) (*ldapClient, *tls.Conn) {
	t.Helper()
	c := connectTCP(t, srv)
	testutil.Equal(t, "StartTLS", c.extended(startTLS, nil).code, ldap.ResultSuccess)
	conn := tls.Client(c.conn, tlsClient(cert))
	c.conn = conn
	return c, conn
}

// connectLDAPS opens a connection that uses TLS from the start.
func connectLDAPS(t *testing.T, srv *LDAPServer, cert *tls.Certificate) (*ldapClient, *tls.Conn) {
	t.Helper()
	listener := testutil.Must(tls.Listen("tcp", "127.0.0.1:0", srv.ldapTLS))(t)
	conn := tls.Client(testutil.Must(net.Dial("tcp", listener.Addr().String()))(t), tlsClient(cert))
	serverSide := testutil.Must(listener.Accept())(t)
	testutil.NoError(t, listener.Close())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleConnection(serverSide, true)
	}()
	t.Cleanup(func() {
		testutil.Close(t, conn.NetConn())
		<-done
	})
	return &ldapClient{t: t, conn: conn}, conn
}

// bindSASL sends a SASL bind and returns the result and the credentials of the
// server, which are nil when it sends none.
func (c *ldapClient) bindSASL(name, mechanism string, credentials []byte) (ldap.ResultCode, []byte) {
	c.t.Helper()
	sasl := bertest.NewEncoder(64)
	sasl.WriteOctetString([]byte(mechanism))
	if credentials != nil {
		sasl.WriteOctetString(credentials)
	}
	bind := testutil.Must(rawBind{3, name, ldap.AuthSASL, sasl.Bytes()}.Encode())(c.t)
	c.send(ldap.ApplicationBindRequest, bind)
	response := c.receive()
	testutil.Equal(c.t, "operation", response.Operation.Tag, ldap.ApplicationBindResponse)
	d := ber.NewBERDecoder(response.Operation.Data)
	code := ldap.ResultCode(testutil.Must(d.ReadEnumerated())(c.t))
	testutil.Must(d.ReadOctetString())(c.t)
	testutil.Must(d.ReadOctetString())(c.t)
	if d.Remaining() == 0 {
		return code, nil
	}
	tag, _, challenge, err := d.ReadTaggedValue()
	testutil.NoError(c.t, err)
	testutil.Equal(c.t, "tag", tag, ldap.ContextTagServerSASLCreds)
	return code, append([]byte{}, challenge...)
}

func (c *ldapClient) user() string {
	c.t.Helper()
	return string(c.extended(whoAmI, nil).value)
}

func (c *ldapClient) mechanisms() []string {
	c.t.Helper()
	entries, code := c.search(searchOptions{rootDSE: true, attributes: []string{"supportedSASLMechanisms"}})
	testutil.Equal(c.t, "root DSE", code, ldap.ResultSuccess)
	return entries[""].attributes["supportedSASLMechanisms"]
}

// RFC 4513, 5.2.3: the certificate of the TLS connection names the user. The name
// in the request has no effect (5.2.1.2), so it gives nobody other rights.
func TestLoginWithCertificate(t *testing.T) {
	authority := newAuthority(t)
	srv := newDirectoryServer(t, exampleRules(), withClientCA(t, authority))
	for path, connect := range map[string]func(*testing.T, *LDAPServer, *tls.Certificate) (*ldapClient, *tls.Conn){"StartTLS": upgrade, "LDAPS": connectLDAPS} {
		t.Run(path, func(t *testing.T) {
			c, _ := connect(t, srv, authority.issue(userSubject("Alice"), nil))
			testutil.Equal(t, "user before the login", c.user(), "")
			testutil.Equal(t, "mechanisms", slices.Equal(c.mechanisms(), []string{"EXTERNAL", "PLAIN"}), true)
			code, challenge := c.bindSASL(rootDN, "EXTERNAL", nil)
			testutil.Equal(t, "login", code, ldap.ResultSuccess)
			testutil.Equal(t, "server sent credentials", challenge != nil, false)
			testutil.Equal(t, "user", c.user(), "dn:"+aliceDN)
			testutil.Equal(t, "own entry", c.replace(aliceDN, "description", path), ldap.ResultSuccess)
			testutil.Equal(t, "entry of bob", c.replace(bobDN, "description", path), ldap.ResultInsufficientAccessRights)
		})
	}
	entries := entriesOf(t, srv)
	testutil.Equal(t, "description of bob", len(entries[bobDN].attributes["description"]), 0)
}

// RFC 4513, 5.2.1.8: a client can name the identity that it wants.
func TestAuthorizationIdentity(t *testing.T) {
	authority := newAuthority(t)
	srv := newDirectoryServer(t, exampleRules(), withClientCA(t, authority))
	c, _ := upgrade(t, srv, authority.issue(userSubject("alice"), nil))
	for identity, want := range map[string]ldap.ResultCode{
		"":              ldap.ResultSuccess,
		"dn:" + aliceDN: ldap.ResultSuccess,
		"DN:UID=Alice, OU=Users,dc=example,0.9.2342.19200300.100.1.25=com": ldap.ResultSuccess,
		"dn:" + bobDN:            ldap.ResultInvalidCredentials,
		"dn:" + rootDN:           ldap.ResultInvalidCredentials,
		"dn:":                    ldap.ResultInvalidCredentials,
		"dn:nonsense":            ldap.ResultInvalidCredentials,
		"u:alice":                ldap.ResultInvalidCredentials,
		aliceDN:                  ldap.ResultInvalidCredentials,
		"dn:" + aliceDN + "\x00": ldap.ResultInvalidCredentials,
	} {
		wantUser := ""
		if want == ldap.ResultSuccess {
			wantUser = "dn:" + aliceDN
		}
		code, _ := c.bindSASL("", "EXTERNAL", []byte(identity))
		testutil.Equal(t, "EXTERNAL as "+identity, code, want)
		testutil.Equal(t, "user after EXTERNAL as "+identity, c.user(), wantUser)
		if strings.Contains(identity, "\x00") {
			continue // PLAIN uses this character between its parts.
		}
		code, _ = c.bindSASL("", "PLAIN", []byte(identity+"\x00"+aliceDN+"\x00"+userSecret))
		testutil.Equal(t, "PLAIN as "+identity, code, want)
		testutil.Equal(t, "user after PLAIN as "+identity, c.user(), wantUser)
	}
}

// docs/ldap-design.md, SASL: only a certificate whose subject is the DN of an
// open entry is a login.
func TestCertificateWithoutAccount(t *testing.T) {
	authority := newAuthority(t)
	srv := newDirectoryServer(t, exampleRules(), withClientCA(t, authority))
	root := connectAs(t, srv, rootDN, rootPW)
	testutil.Equal(t, "disable bob", root.replace(bobDN, "obaDisabled", "TRUE"), ldap.ResultSuccess)
	reversed := userSubject("alice")
	slices.Reverse(reversed)
	for name, subject := range map[string][]subjectPart{
		"unknown user":  userSubject("nobody"),
		"disabled user": userSubject("bob"),
		"root account":  {{oidDC, "com"}, {oidDC, "example"}, {oidCN, "admin"}},
		"wrong order":   reversed,
		"unknown type":  append(userSubject("alice"), subjectPart{"1.3.6.1.4.1.99999.1", "x"}),
		"one more name": append(userSubject("alice"), subjectPart{oidCN, "x"}),
		"other text":    {{oidCN, aliceDN}},
		"NUL":           append(userSubject("alice")[:3], subjectPart{oidUID, "alice\x00x"}),
		"empty":         nil,
	} {
		c, _ := upgrade(t, srv, authority.issue(subject, nil))
		testutil.Equal(t, "login with a password, "+name, c.bind(aliceDN, userSecret), ldap.ResultSuccess)
		code, _ := c.bindSASL(aliceDN, "EXTERNAL", nil)
		testutil.Equal(t, "login, "+name, code, ldap.ResultInvalidCredentials)
		testutil.Equal(t, "user, "+name, c.user(), "")
	}
}

// RFC 4513, 5.2.3: without a certificate the result must be
// inappropriateAuthentication, and the connection stays usable.
func TestExternalWithoutCertificate(t *testing.T) {
	authority := newAuthority(t)
	plain := newDirectoryServer(t, exampleRules(), withCertificate(t))
	asking := newDirectoryServer(t, exampleRules(), withClientCA(t, authority))
	noTLS := connectTCP(t, asking)
	noCert, _ := upgrade(t, asking, nil)
	notAsked, _ := connectLDAPS(t, plain, authority.issue(userSubject("alice"), nil))
	for name, c := range map[string]*ldapClient{"no TLS": noTLS, "no certificate": noCert, "server without a client CA": notAsked} {
		code, _ := c.bindSASL(aliceDN, "EXTERNAL", nil)
		testutil.Equal(t, name, code, ldap.ResultInappropriateAuthentication)
		testutil.Equal(t, "user, "+name, c.user(), "")
		testutil.Equal(t, "login with a password, "+name, c.bind(aliceDN, userSecret), ldap.ResultSuccess)
	}
	testutil.Equal(t, "mechanisms without TLS", len(noTLS.mechanisms()), 0)
	testutil.Equal(t, "mechanisms without a certificate", slices.Equal(noCert.mechanisms(), []string{"PLAIN"}), true)
}

// A certificate that proves nothing ends the handshake.
func TestForeignCertificateIsRefused(t *testing.T) {
	authority := newAuthority(t)
	srv := newDirectoryServer(t, exampleRules(), withClientCA(t, authority))
	alice := userSubject("alice")
	for name, cert := range map[string]*tls.Certificate{
		"other authority with the same name": newAuthority(t).issue(alice, nil),
		"expired":                            authority.issue(alice, func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) }),
		"certificate of a server": authority.issue(alice, func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}),
	} {
		for path, connect := range map[string]func(*testing.T, *LDAPServer, *tls.Certificate) (*ldapClient, *tls.Conn){"StartTLS": upgrade, "LDAPS": connectLDAPS} {
			_, conn := connect(t, srv, cert)
			testutil.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
			err := conn.Handshake()
			if err == nil { // In TLS 1.3 the client learns of the refusal afterwards.
				_, err = conn.Read(make([]byte, 1))
			}
			if err == nil || !strings.Contains(err.Error(), "remote error: tls:") {
				t.Errorf("%s by %s: error = %v, want a TLS alert of the server", name, path, err)
			}
		}
	}
}

// RFC 4616: PLAIN is a login with a password. The server takes it only with TLS,
// also when it allows a simple bind without TLS.
func TestLoginWithPlain(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t), func(cfg *config.Config) {
		cfg.Security.RateLimit.Enabled = true
		cfg.Security.RateLimit.MaxAttempts = 2
		cfg.Security.RateLimit.LockoutDuration = time.Hour
	})
	message := func(name, password string) []byte { return []byte("\x00" + name + "\x00" + password) }

	open := connectTCP(t, srv)
	for _, credentials := range [][]byte{nil, message(aliceDN, userSecret), message(aliceDN, "wrong"), message(aliceDN, "wrong")} {
		code, challenge := open.bindSASL("", "PLAIN", credentials)
		testutil.Equal(t, "PLAIN without TLS", code, ldap.ResultConfidentialityRequired)
		testutil.Equal(t, "challenge without TLS", challenge != nil, false)
	}

	c, _ := upgrade(t, srv, nil)
	// RFC 4422, 5: an empty challenge asks for the message.
	code, challenge := c.bindSASL("", "PLAIN", nil)
	testutil.Equal(t, "PLAIN without a message", code, ldap.ResultSASLBindInProgress)
	testutil.Equal(t, "empty challenge", challenge != nil && len(challenge) == 0, true)
	testutil.Equal(t, "user during the login", c.user(), "")
	for _, name := range []string{aliceDN, "dn:" + aliceDN} {
		code, challenge = c.bindSASL(rootDN, "PLAIN", message(name, userSecret))
		testutil.Equal(t, "login of "+name, code, ldap.ResultSuccess)
		testutil.Equal(t, "challenge after the login", challenge != nil, false)
		testutil.Equal(t, "user", c.user(), "dn:"+aliceDN)
	}
	code, _ = c.bindSASL("", "PLAIN", message(rootDN, rootPW))
	testutil.Equal(t, "login of the root account", code, ldap.ResultSuccess)

	// None of these is a login, and none counts as a wrong password of alice.
	for name, wrong := range map[string]string{
		"empty": "", "no parts": aliceDN, "two parts": aliceDN + "\x00" + userSecret, "four parts": "\x00" + aliceDN + "\x00" + userSecret + "\x00",
		"no name": "\x00\x00" + userSecret, "no password": "\x00" + aliceDN + "\x00", "nothing": "\x00\x00", "empty DN": "\x00dn:\x00" + userSecret,
		"blank name": "\x00 \x00" + userSecret, "no UTF-8": "\x00" + aliceDN + "\x00\xff", "user name": "\x00alice\x00" + userSecret,
	} {
		code, _ = c.bindSASL("", "PLAIN", []byte(wrong))
		testutil.Equal(t, "PLAIN, "+name, code, ldap.ResultInvalidCredentials)
		testutil.Equal(t, "user, "+name, c.user(), "")
	}
	testutil.Equal(t, "locked", srv.backend.IsAccountLocked(aliceDN), false)

	for range 2 {
		code, _ = c.bindSASL("", "PLAIN", message(aliceDN, "wrong"))
		testutil.Equal(t, "wrong password", code, ldap.ResultInvalidCredentials)
	}
	code, _ = c.bindSASL("", "PLAIN", message(aliceDN, userSecret))
	testutil.Equal(t, "login of a locked account", code, ldap.ResultInvalidCredentials)
}

// Wrong passwords of somebody else must not keep the owner of a certificate out,
// and a login with a certificate must not give more tries for the password.
func TestCertificateAndFailedPasswords(t *testing.T) {
	authority := newAuthority(t)
	srv := newDirectoryServer(t, exampleRules(), withClientCA(t, authority), func(cfg *config.Config) {
		cfg.Security.RateLimit.Enabled = true
		cfg.Security.RateLimit.MaxAttempts = 2
		cfg.Security.RateLimit.LockoutDuration = time.Hour
	})
	c, _ := upgrade(t, srv, authority.issue(userSubject("alice"), nil))
	for range 2 {
		testutil.Equal(t, "wrong password", connect(t, srv).bind(aliceDN, "wrong"), ldap.ResultInvalidCredentials)
		code, _ := c.bindSASL("", "EXTERNAL", nil)
		testutil.Equal(t, "login with the certificate", code, ldap.ResultSuccess)
	}
	testutil.Equal(t, "login with the password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultInvalidCredentials)
}

// docs/configuration.md: the client CA changes without a restart. A wrong file
// leaves the old one in use.
func TestClientCAChangesWithoutRestart(t *testing.T) {
	l := startLiveServer(t)
	dn, added := l.addUser(userSecret)
	testutil.Equal(t, "user added", added, true)
	authority := newAuthority(t)
	uid := strings.TrimPrefix(strings.Split(dn, ",")[0], "uid=")
	cert := authority.issue(userSubject(uid), nil)
	login := func() ldap.ResultCode {
		conn := testutil.Must(tls.Dial("tcp", l.tlsAddress, tlsClient(cert)))(t)
		defer testutil.Close(t, conn.NetConn())
		code, _ := (&ldapClient{t: t, conn: conn}).bindSASL("", "EXTERNAL", nil)
		return code
	}
	testutil.Equal(t, "login before the change", login(), ldap.ResultInappropriateAuthentication)
	l.patch("server", fmt.Sprintf(`{"tlsClientCA":%q}`, authority.file()))
	waitFor(t, "the change takes effect", func() bool { return login() == ldap.ResultSuccess })

	broken := filepath.Join(t.TempDir(), "broken.pem")
	testutil.NoError(t, os.WriteFile(broken, []byte("no certificate"), 0o600))
	for _, path := range []string{broken, broken + ".missing"} {
		cfg := l.configManager.GetConfig().Server
		cfg.TLSClientCA = path
		if err := l.loadTLS(&cfg); err == nil {
			t.Errorf("client CA %s was accepted", path)
		}
		testutil.Equal(t, "login after a wrong file", login(), ldap.ResultSuccess)
	}
}
