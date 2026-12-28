package peer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

const testData = "data-1"

// greet connects like a server and says hello. It returns the refusal.
func greet(t *testing.T, to *station, config *tls.Config, dataID string) error {
	t.Helper()
	raw := testutil.Must(net.DialTimeout("tcp", to.Addr(), 5*time.Second))(t)
	defer testutil.Close(t, raw)
	testutil.NoError(t, raw.SetDeadline(time.Now().Add(5*time.Second)))
	c := tls.Client(raw, config)
	if err := c.Handshake(); err != nil {
		return err
	}
	var hello wire.Writer
	hello.Byte(protocolVersion)
	hello.Byte(byte(forSigns))
	hello.String(dataID)
	frames := &conn{Conn: c}
	if err := frames.writeFrame(hello.Data()); err != nil {
		return err
	}
	reply, err := frames.readFrame()
	if err != nil {
		return err
	}
	if refusal := wire.NewReader(reply).String(); refusal != "" {
		return errors.New(refusal)
	}
	return errors.Join(frames.writeFrame([]byte{1}), frames.writeFrame(encodeMessage(heartbeat(2, to.id, 1))))
}

// impostor returns an authority with the names of the real one and its own key.
func impostor(t *testing.T, real KeyPair) KeyPair {
	t.Helper()
	ca, _, err := real.parse()
	testutil.NoError(t, err)
	return testutil.Must(sign(&x509.Certificate{
		Subject:               ca.Subject,
		KeyUsage:              ca.KeyUsage,
		IsCA:                  true,
		BasicConstraintsValid: true,
		PermittedDNSDomains:   ca.PermittedDNSDomains,
	}, testValidity, nil, nil))(t)
}

// docs/cluster-design.md, Certificates: only a server with a certificate of this
// cluster gets in, and TLS 1.3 is the only version.
func TestOnlyServersOfTheClusterGetIn(t *testing.T) {
	authority, foreign := newAuthority(t), newAuthority(t)
	server := newStation(t, authority, 1, testData, echo)
	own := func() *tls.Config { return newCredentials(t, authority, 2).client(1) }
	with := func(change func(*tls.Config)) *tls.Config {
		config := own()
		change(config)
		return config
	}
	certificateOf := func(c *Credentials) func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return c.load() }
	}

	testutil.NoError(t, greet(t, server, own(), testData))
	testutil.Equal(t, "sender", server.wait(t).message.From, 2)

	for name, tt := range map[string]struct {
		config *tls.Config
		dataID string
	}{
		"no certificate": {with(func(c *tls.Config) { c.GetClientCertificate = nil }), testData},
		"another authority": {with(func(c *tls.Config) {
			c.GetClientCertificate = certificateOf(newCredentials(t, foreign, 2))
		}), testData},
		"another authority with the name of this cluster": {with(func(c *tls.Config) {
			c.GetClientCertificate = certificateOf(newCredentials(t, impostor(t, authority), 2))
		}), testData},
		"the ID of the server itself": {with(func(c *tls.Config) {
			c.GetClientCertificate = certificateOf(newCredentials(t, authority, 1))
		}), testData},
		"TLS 1.2":    {with(func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS12, tls.VersionTLS12 }), testData},
		"other data": {own(), "data-2"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := greet(t, server, tt.config, tt.dataID); err == nil {
				t.Error("the server took the connection")
			}
			server.nothing(t)
		})
	}

	server.remove(2)
	if err := greet(t, server, own(), testData); err == nil {
		t.Error("the server took a removed member")
	}
	server.nothing(t)
}

// A server that calls node 2 must not take an answer from node 3 or from a
// foreign cluster.
func TestTheAnsweringServerMustBeTheRightOne(t *testing.T) {
	authority := newAuthority(t)
	caller := newStation(t, authority, 1, testData, echo)
	third := newStation(t, authority, 3, testData, echo)
	foreign := newStation(t, newAuthority(t), 2, testData, echo)
	for name, addr := range map[string]string{"node 3": third.Addr(), "a foreign node 2": foreign.Addr()} {
		_, sent, err := caller.Request(context.Background(), consensus.Member{ID: 2, Addr: addr}, []byte("secret"))
		if err == nil || sent {
			t.Errorf("%s: sent = %v, error = %v, want a refusal before the request", name, sent, err)
		}
	}
}

// A member can speak only for itself.
func TestForgedSenderIsRefused(t *testing.T) {
	authority := newAuthority(t)
	server := newStation(t, authority, 1, testData, echo)
	third := newStation(t, authority, 3, testData, echo)
	third.Send(server.member(), heartbeat(2, 1, 9))
	server.nothing(t)
	third.Send(server.member(), heartbeat(3, 2, 9))
	server.nothing(t)
}

func TestRemovedServerLosesItsConnection(t *testing.T) {
	authority := newAuthority(t)
	first := newStation(t, authority, 1, testData, echo)
	second := newStation(t, authority, 2, testData, echo)
	second.Send(first.member(), heartbeat(2, 1, 1))
	first.wait(t)
	testutil.Must(ask(second, first, "before"))(t)

	first.remove(2)
	second.Send(first.member(), heartbeat(2, 1, 2))
	first.nothing(t)
	if answer, err := ask(second, first, "after"); err == nil {
		t.Errorf("a removed server got the answer %q", answer)
	}
}

// A new server takes the data ID of its cluster and keeps it.
func TestNewServerTakesTheDataOfItsCluster(t *testing.T) {
	authority := newAuthority(t)
	first := newStation(t, authority, 1, testData, echo)
	other := newStation(t, authority, 3, "data-2", echo)
	joining := newStation(t, authority, 2, "", echo)
	testutil.Must(ask(first, joining, "x"))(t)
	testutil.Equal(t, "data of the new server", joining.DataID(), testData)
	if _, err := ask(joining, other, "x"); err == nil {
		t.Error("the server mixes with other data")
	}
	testutil.Equal(t, "data after the refusal", joining.DataID(), testData)
}

// A member that lost its data gets no connection in either direction, and it does
// not take the ID of the data, because it would pass for a good member then.
func TestMemberThatLostItsDataIsRefused(t *testing.T) {
	authority := newAuthority(t)
	first := newStation(t, authority, 1, testData, echo)
	first.joined = []uint64{2}
	empty := newStation(t, authority, 2, "", echo)
	for name, sides := range map[string][2]*station{"it is called": {first, empty}, "it calls": {empty, first}} {
		if answer, err := ask(sides[0], sides[1], "x"); err == nil {
			t.Errorf("%s: answer %q", name, answer)
		}
		testutil.Equal(t, name+": data of the empty server", empty.DataID(), "")
	}
}

func TestCredentialsAreChecked(t *testing.T) {
	authority, foreign := newAuthority(t), newAuthority(t)
	pair := testutil.Must(authority.Issue(2, testValidity))(t)
	other := testutil.Must(authority.Issue(3, testValidity))(t)
	expired := testutil.Must(authority.Issue(2, -time.Minute))(t)
	for name, files := range map[string]Files{
		"another authority":  writeFiles(t, foreign.Cert, pair),
		"another key":        writeFiles(t, authority.Cert, KeyPair{Cert: pair.Cert, Key: other.Key}),
		"expired":            writeFiles(t, authority.Cert, expired),
		"no certificate":     writeFiles(t, []byte("text"), pair),
		"the authority":      writeFiles(t, authority.Cert, authority),
		"missing files":      {CA: "none", Cert: "none", Key: "none"},
		"missing own files":  {CA: writeFiles(t, authority.Cert, pair).CA, Cert: "none", Key: "none"},
		"certificate as key": writeFiles(t, authority.Cert, KeyPair{Cert: pair.Cert, Key: pair.Cert}),
	} {
		if c, err := LoadCredentials(files); err == nil {
			t.Errorf("%s: loaded %+v", name, c.Identity)
		}
	}
	if _, err := authority.Issue(0, testValidity); err == nil {
		t.Error("issued a certificate for server 0")
	}
	if _, err := pair.Issue(4, testValidity); err == nil {
		t.Error("the certificate of a server issued another one")
	}
	if _, err := (KeyPair{Cert: authority.Cert, Key: foreign.Key}).Issue(4, testValidity); err == nil {
		t.Error("a foreign key signed for the authority")
	}
}

// Every key is its own, and a certificate does not outlive its authority.
func TestIssuedCertificates(t *testing.T) {
	authority := newAuthority(t)
	c := newCredentials(t, authority, 7)
	testutil.Equal(t, "node", c.Node, 7)
	first := testutil.Must(authority.Issue(7, testValidity))(t)
	if second := testutil.Must(authority.Issue(7, testValidity))(t); slices.Equal(first.Key, second.Key) {
		t.Error("two certificates share a key")
	}
	long := testutil.Must(authority.Issue(7, 1000*testValidity))(t)
	ca, _, err := authority.parse()
	testutil.NoError(t, err)
	cert := testutil.Must(tls.X509KeyPair(long.Cert, long.Key))(t)
	testutil.Equal(t, "outlives the authority", cert.Leaf.NotAfter.After(ca.NotAfter), false)
	testutil.Equal(t, "can sign", cert.Leaf.IsCA || cert.Leaf.KeyUsage&x509.KeyUsageCertSign != 0, false)
}

// A renewed certificate counts without a restart.
func TestRenewedCertificateNeedsNoRestart(t *testing.T) {
	authority := newAuthority(t)
	first := newStation(t, authority, 1, testData, echo)
	second := newStation(t, authority, 2, testData, echo)
	files := first.config.Credentials.files
	testutil.NoError(t, os.Remove(files.Cert))
	if _, err := ask(second, first, "x"); err == nil {
		t.Fatal("the server answers without a certificate")
	}
	renewed := testutil.Must(authority.Issue(1, testValidity))(t)
	testutil.NoError(t, errors.Join(os.WriteFile(files.Cert, renewed.Cert, 0o600), os.WriteFile(files.Key, renewed.Key, 0o600)))
	testutil.Must(ask(second, first, "x"))(t)
}
