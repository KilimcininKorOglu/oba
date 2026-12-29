package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/configuration.md: the server asks for the certificates of clients only on
// TLS connections, so a client CA alone would have no effect.
func TestClientCANeedsCertificate(t *testing.T) {
	config, err := ParseConfig([]byte("server:\n  tlsCert: server.crt\n  tlsKey: server.key\n  tlsClientCA: clients.crt\n"))
	testutil.NoError(t, err)
	testutil.Equal(t, "errors with a certificate", len(ValidateConfig(config)), 0)
	testutil.NoError(t, config.ResolvePaths())
	testutil.Equal(t, "client CA", config.Server.TLSClientCA, testutil.Must(filepath.Abs("clients.crt"))(t))

	config.Server.TLSCert, config.Server.TLSKey = "", ""
	errs := ValidateConfig(config)
	var invalid ValidationError
	if len(errs) != 1 || !errors.As(errs[0], &invalid) || invalid.Field != "server.tlsClientCA" {
		t.Errorf("errors without a certificate = %v, want one for server.tlsClientCA", errs)
	}
}
