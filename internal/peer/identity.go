package peer

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// domain ends the names in the certificates. RFC 9476 keeps .internal names out
// of the public DNS, and nothing resolves them.
const domain = ".oba.internal"

// ErrIdentity means that a certificate does not name a server of a cluster.
var ErrIdentity = errors.New("peer: the certificate names no cluster server")

// Identity is what a certificate says about a server.
type Identity struct {
	Cluster string
	Node    uint64
}

func (i Identity) serverName() string {
	return fmt.Sprintf("node-%d.%s%s", i.Node, i.Cluster, domain)
}

func identityOf(cert *x509.Certificate) (Identity, error) {
	if len(cert.DNSNames) != 1 {
		return Identity{}, ErrIdentity
	}
	node, cluster, _ := strings.Cut(strings.TrimSuffix(cert.DNSNames[0], domain), ".")
	id, err := strconv.ParseUint(strings.TrimPrefix(node, "node-"), 10, 64)
	identity := Identity{Cluster: cluster, Node: id}
	if err != nil || id == 0 || cluster == "" || identity.serverName() != cert.DNSNames[0] {
		return Identity{}, ErrIdentity
	}
	return identity, nil
}

// KeyPair is a certificate and its private key in PEM form.
type KeyPair struct {
	Cert, Key []byte
}

// NewAuthority creates the certificate authority of a new cluster. It can sign
// only names of this cluster.
func NewAuthority(validity time.Duration) (KeyPair, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return KeyPair{}, err
	}
	cluster := hex.EncodeToString(id)
	return sign(&x509.Certificate{
		Subject:                     pkix.Name{CommonName: "Oba cluster " + cluster},
		KeyUsage:                    x509.KeyUsageCertSign,
		IsCA:                        true,
		BasicConstraintsValid:       true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{cluster + domain},
	}, validity, nil, nil)
}

// Issue creates the certificate of a server.
func (authority KeyPair) Issue(node uint64, validity time.Duration) (KeyPair, error) {
	ca, key, err := authority.parse()
	if err != nil {
		return KeyPair{}, err
	}
	if !ca.IsCA || len(ca.PermittedDNSDomains) != 1 || node == 0 {
		return KeyPair{}, ErrIdentity
	}
	name := Identity{Cluster: strings.TrimSuffix(ca.PermittedDNSDomains[0], domain), Node: node}.serverName()
	return sign(&x509.Certificate{
		Subject:     pkix.Name{CommonName: fmt.Sprintf("Oba server %d", node)},
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:    []string{name},
	}, validity, ca, key)
}

func (authority KeyPair) parse() (*x509.Certificate, *ecdsa.PrivateKey, error) {
	certBlock, _ := pem.Decode(authority.Cert)
	keyBlock, _ := pem.Decode(authority.Key)
	if certBlock == nil || keyBlock == nil {
		return nil, nil, errors.New("peer: the authority is not in PEM form")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	signer, ok := key.(*ecdsa.PrivateKey)
	if !ok || !signer.PublicKey.Equal(cert.PublicKey) {
		return nil, nil, errors.New("peer: the key does not belong to the authority")
	}
	return cert, signer, nil
}

// sign completes the template and signs it. Without a parent it signs itself.
func sign(template *x509.Certificate, validity time.Duration, parent *x509.Certificate, signer *ecdsa.PrivateKey) (KeyPair, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return KeyPair{}, err
	}
	template.SerialNumber, err = rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return KeyPair{}, err
	}
	template.NotBefore = time.Now().Add(-5 * time.Minute) // The clocks of the servers can differ.
	template.NotAfter = time.Now().Add(validity)
	if parent == nil {
		parent, signer = template, key
	} else if template.NotAfter.After(parent.NotAfter) {
		template.NotAfter = parent.NotAfter
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		return KeyPair{}, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return KeyPair{}, err
	}
	return KeyPair{
		Cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
		Key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}),
	}, nil
}
