package tests

import (
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestIntegrationTLS checks the versions that the LDAPS port accepts, each with
// a login over the connection.
func TestIntegrationTLS(t *testing.T) {
	srv := startServer(t)
	for name, version := range map[string]uint16{"TLS 1.2": tls.VersionTLS12, "TLS 1.3": tls.VersionTLS13} {
		t.Run(name, func(t *testing.T) {
			conn := testutil.Must(dialTLS(srv, version))(t)
			defer testutil.Close(t, conn)
			testutil.Equal(t, "version", conn.ConnectionState().Version, version)
			testutil.NoError(t, performBind(conn, rootDN, rootPassword))
		})
	}

	// RFC 8996 forbids TLS 1.1.
	t.Run("TLS 1.1", func(t *testing.T) {
		if conn, err := dialTLS(srv, tls.VersionTLS11); err == nil {
			testutil.Close(t, conn)
			t.Error("the server accepted TLS 1.1")
		}
	})
}

func dialTLS(srv *TestServer, version uint16) (*tls.Conn, error) {
	return tls.Dial("tcp", srv.TLSAddress(), &tls.Config{
		InsecureSkipVerify: true, // The certificate is self-signed.
		MinVersion:         version,
		MaxVersion:         version,
	})
}

// TestIntegrationConcurrent checks logins of many clients at the same time.
func TestIntegrationConcurrent(t *testing.T) {
	srv := startServer(t)

	t.Run("one connection after another", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				for range 5 {
					if err := connectAndBind(srv, rootDN, rootPassword); err != nil {
						t.Errorf("concurrent bind: %v", err)
					}
				}
			})
		}
		wg.Wait()
	})

	t.Run("open connections", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 20 {
			conn := dialTestServer(t, srv)
			wg.Go(func() {
				if err := performBind(conn, "", ""); err != nil {
					t.Errorf("bind on an open connection: %v", err)
				}
			})
		}
		wg.Wait()
	})
}

// connectAndBind opens a connection, logs in and closes the connection.
func connectAndBind(srv *TestServer, dn, password string) error {
	conn, err := net.Dial("tcp", srv.Address())
	if err != nil {
		return err
	}
	return errors.Join(performBind(conn, dn, password), conn.Close())
}
