// Package tests runs the oba program with a config file and talks to it over the
// network, in the way of a client.
package tests

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	rootDN       = "cn=admin,dc=test,dc=com"
	rootPassword = "secret"

	// startLimit is far above the time that a server needs to start or stop.
	startLimit = 30 * time.Second
)

// program is the path of the oba program that TestMain builds.
var program string

func TestMain(m *testing.M) {
	code, err := buildAndRun(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func buildAndRun(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "oba-program-*")
	if err != nil {
		return 1, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	program = filepath.Join(dir, "oba")
	if output, err := exec.Command("go", "build", "-o", program, "../cmd/oba").CombinedOutput(); err != nil {
		return 1, fmt.Errorf("build oba: %w\n%s", err, output)
	}
	return m.Run(), nil
}

// TestServer is a running oba program with an empty directory. Everybody may
// read it, and only the root user may change it.
type TestServer struct {
	address    string
	tlsAddress string
}

// startServer starts a server that the end of the test stops.
func startServer(t *testing.T) *TestServer {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	dir := t.TempDir()
	srv := &TestServer{address: testutil.FreeAddr(t), tlsAddress: testutil.FreeAddr(t)}
	writeCertificate(t, dir)
	configFile := filepath.Join(dir, "config.yaml")
	testutil.NoError(t, os.WriteFile(configFile, fmt.Appendf(nil, `server:
  address: %q
  tlsAddress: %q
  tlsCert: "%[3]s/cert.pem"
  tlsKey: "%[3]s/key.pem"
directory:
  baseDN: "dc=test,dc=com"
  rootDN: %[4]q
  rootPassword: %[5]q
storage:
  dataDir: "%[3]s/data"
logging:
  level: "error"
security:
  allowPlaintextBind: true
rest:
  enabled: false
acl:
  defaultPolicy: "deny"
  rules:
    - target: "*"
      subject: "*"
      rights: ["read", "search"]
`, srv.address, srv.tlsAddress, dir, rootDN, rootPassword), 0o600))

	var output bytes.Buffer
	cmd := exec.Command(program, "serve", "--config", configFile)
	cmd.Stdout, cmd.Stderr = &output, &output
	testutil.NoError(t, cmd.Start())
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() { stopServer(t, cmd, ended, &output) })

	for _, address := range []string{srv.address, srv.tlsAddress} {
		waitForListener(t, address)
	}
	return srv
}

// stopServer ends the program with the signal of an operator. It must end
// without an error.
func stopServer(t *testing.T, cmd *exec.Cmd, ended <-chan error, output *bytes.Buffer) {
	t.Helper()
	// The program can have ended by itself, which the exit status tells.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("stop the server: %v", err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("the server ended with %v:\n%s", err, output)
		}
	case <-time.After(startLimit):
		t.Errorf("the server did not stop, kill it: %v", cmd.Process.Kill())
	}
}

func waitForListener(t *testing.T, address string) {
	t.Helper()
	for deadline := time.Now().Add(startLimit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if conn, err := net.Dial("tcp", address); err == nil {
			testutil.Close(t, conn)
			return
		}
	}
	t.Fatalf("nothing listens on %s", address)
}

// writeCertificate writes cert.pem and key.pem of a self-signed certificate.
func writeCertificate(t *testing.T, dir string) {
	t.Helper()
	key := testutil.Must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))(t)
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	cert := testutil.Must(x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key))(t)
	for name, block := range map[string]*pem.Block{
		"cert.pem": {Type: "CERTIFICATE", Bytes: cert},
		"key.pem":  {Type: "EC PRIVATE KEY", Bytes: testutil.Must(x509.MarshalECPrivateKey(key))(t)},
	} {
		testutil.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600))
	}
}

// Address returns the LDAP address of the server.
func (s *TestServer) Address() string { return s.address }

// TLSAddress returns the LDAPS address of the server.
func (s *TestServer) TLSAddress() string { return s.tlsAddress }

// addTestEntry adds an entry as the root user. The attributes are pairs of a
// name and a value, and a name may repeat.
func addTestEntry(t *testing.T, srv *TestServer, dn string, objectClasses []string, attributes ...string) {
	t.Helper()
	list := []ldap.Attribute{{Type: "objectClass"}}
	for _, class := range objectClasses {
		list[0].Values = append(list[0].Values, []byte(class))
	}
	for pair := range slices.Chunk(attributes, 2) {
		i := slices.IndexFunc(list, func(attr ldap.Attribute) bool { return attr.Type == pair[0] })
		if i < 0 {
			i = len(list)
			list = append(list, ldap.Attribute{Type: pair[0]})
		}
		list[i].Values = append(list[i].Values, []byte(pair[1]))
	}
	resp := exchange(t, dialAsRoot(t, srv), createAddRequest(2, dn, list))
	testutil.Equal(t, "result code of the add of "+dn, parseAddResponse(resp), ldap.ResultSuccess)
}

// person holds the object classes of a user.
var person = []string{"inetOrgPerson", "organizationalPerson", "person", "top"}

// addPeople adds two users.
func addPeople(t *testing.T, srv *TestServer) {
	t.Helper()
	addTestEntry(t, srv, aliceDN, person, "uid", "alice", "cn", "Alice Smith", "sn", "Smith", "mail", "alice@test.com")
	addTestEntry(t, srv, bobDN, person, "uid", "bob", "cn", "Bob Jones", "sn", "Jones", "mail", "bob@test.com")
}
