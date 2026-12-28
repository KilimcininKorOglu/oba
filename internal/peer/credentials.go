package peer

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
)

// Files are the paths of the certificates of a server.
type Files struct {
	CA, Cert, Key string
}

// Credentials prove who this server is and check who another one is.
type Credentials struct {
	Identity

	files     Files
	authority *x509.CertPool
}

// LoadCredentials reads the files and checks that they fit together.
func LoadCredentials(files Files) (*Credentials, error) {
	ca, err := os.ReadFile(files.CA)
	if err != nil {
		return nil, fmt.Errorf("read the cluster authority: %w", err)
	}
	c := &Credentials{files: files, authority: x509.NewCertPool()}
	if !c.authority.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("peer: %s holds no certificate", files.CA)
	}
	cert, err := c.load()
	if err != nil {
		return nil, err
	}
	c.Identity, err = identityOf(cert.Leaf)
	return c, err
}

// load reads the certificate of this server. Each handshake calls it, so a
// renewed certificate needs no restart.
func (c *Credentials) load() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(c.files.Cert, c.files.Key)
	if err != nil {
		return nil, fmt.Errorf("read the cluster certificate: %w", err)
	}
	_, err = cert.Leaf.Verify(x509.VerifyOptions{
		Roots:     c.authority,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		return nil, fmt.Errorf("check the cluster certificate: %w", err)
	}
	return &cert, nil
}

// server returns the TLS configuration of a server that accepts a connection.
func (c *Credentials) server() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		ClientAuth:     tls.RequireAndVerifyClientCert,
		ClientCAs:      c.authority,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return c.load() },
		VerifyConnection: func(state tls.ConnectionState) error {
			_, err := c.remote(state)
			return err
		},
	}
}

// client returns the TLS configuration for a connection to one server. Another
// server that answers there has another name in its certificate and is refused.
func (c *Credentials) client(node uint64) *tls.Config {
	return &tls.Config{
		MinVersion:           tls.VersionTLS13,
		RootCAs:              c.authority,
		ServerName:           Identity{Cluster: c.Cluster, Node: node}.serverName(),
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return c.load() },
	}
}

// remote returns the ID of the server at the other end.
func (c *Credentials) remote(state tls.ConnectionState) (uint64, error) {
	if len(state.PeerCertificates) == 0 {
		return 0, ErrIdentity
	}
	identity, err := identityOf(state.PeerCertificates[0])
	switch {
	case err != nil:
		return 0, err
	case identity.Cluster != c.Cluster:
		return 0, errors.New("peer: the certificate names another cluster")
	case identity.Node == c.Node:
		return 0, errors.New("peer: the certificate names this server")
	}
	return identity.Node, nil
}
