package config

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// clusterConfig is the valid configuration of a member.
func clusterConfig() *Config {
	config := DefaultConfig()
	config.Cluster = ClusterConfig{
		Enabled: true, Listen: ":4445", CACert: "/certs/ca.crt", Cert: "/certs/node.crt", Key: "/certs/node.key",
		Peers: []PeerConfig{{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}},
	}
	return config
}

// docs/cluster-design.md, Certificates: a server without certificates does not
// start. A wrong list of members would found a wrong cluster.
func TestInvalidClusterIsRefused(t *testing.T) {
	testutil.Equal(t, "errors of a valid cluster", len(ValidateConfig(clusterConfig())), 0)
	for name, tt := range map[string]struct {
		change func(*ClusterConfig)
		field  string
	}{
		"no authority":        {func(c *ClusterConfig) { c.CACert = "" }, "cluster.caCert"},
		"no certificate":      {func(c *ClusterConfig) { c.Cert = "" }, "cluster.cert"},
		"no key":              {func(c *ClusterConfig) { c.Key = "" }, "cluster.key"},
		"no port":             {func(c *ClusterConfig) { c.Listen = "node" }, "cluster.listen"},
		"join with peers":     {func(c *ClusterConfig) { c.Join, c.Address = true, "one.example.com:4445" }, "cluster.join"},
		"join, no address":    {func(c *ClusterConfig) { c.Join, c.Peers = true, nil }, "cluster.address"},
		"alone, no address":   {func(c *ClusterConfig) { c.Peers = nil }, "cluster.address"},
		"address of nobody":   {func(c *ClusterConfig) { c.Address = "0.0.0.0:4445" }, "cluster.address"},
		"address, no host":    {func(c *ClusterConfig) { c.Address = ":4445" }, "cluster.address"},
		"address, bad port":   {func(c *ClusterConfig) { c.Address = "one.example.com:99999" }, "cluster.address"},
		"peer without ID":     {func(c *ClusterConfig) { c.Peers[1].ID = 0 }, "cluster.peers[1].id"},
		"same ID twice":       {func(c *ClusterConfig) { c.Peers[1].ID = 1 }, "cluster.peers[1].id"},
		"same address twice":  {func(c *ClusterConfig) { c.Peers[1].Addr = c.Peers[0].Addr }, "cluster.peers[1].addr"},
		"peer without a host": {func(c *ClusterConfig) { c.Peers[0].Addr = ":4445" }, "cluster.peers[0].addr"},
	} {
		config := clusterConfig()
		tt.change(&config.Cluster)
		errs := ValidateConfig(config)
		if len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), tt.field+": ") {
			t.Errorf("%s: errors %v, want one for %s", name, errs, tt.field)
		}
	}
}

// docs/ldap-design.md, Passwords Without Encryption: only a clear yes, in the file
// or in the environment, lets passwords travel without TLS.
func TestPlaintextBindSetting(t *testing.T) {
	const file = "security:\n  allowPlaintextBind: "
	environment := func(value string) func(string) string {
		return func(name string) string {
			return map[string]string{"OBA_SECURITY_ALLOW_PLAINTEXT_BIND": value}[name]
		}
	}
	for name, tt := range map[string]struct {
		file, environment string
		want              bool
	}{
		"nothing":                  {"", "", false},
		"file":                     {file + "true\n", "", true},
		"environment":              {"", "true", true},
		"environment against file": {file + "true\n", "false", false},
	} {
		config := testutil.Must(ParseConfig([]byte(tt.file)))(t)
		testutil.NoError(t, config.Security.ApplyEnvironment(environment(tt.environment)))
		testutil.Equal(t, name, config.Security.AllowPlaintextBind, tt.want)
	}

	security := DefaultConfig().Security
	_, err := ParseConfig([]byte(file + "ture\n"))
	for name, err := range map[string]error{"file": err, "environment": security.ApplyEnvironment(environment("ture"))} {
		if !errors.Is(err, ErrInvalidBool) {
			t.Errorf("unclear value in the %s: error %v, want a refusal", name, err)
		}
	}
	testutil.Equal(t, "setting after a refusal", security.AllowPlaintextBind, false)
}

func TestClusterFromTheEnvironment(t *testing.T) {
	variables := map[string]string{
		"OBA_CLUSTER_ENABLED": "true", "OBA_CLUSTER_LISTEN": ":4445", "OBA_CLUSTER_ADDRESS": "two.example.com:4445",
		"OBA_CLUSTER_CA_CERT": "/certs/ca.crt", "OBA_CLUSTER_CERT": "/certs/node.crt", "OBA_CLUSTER_KEY": "/certs/node.key",
		"OBA_CLUSTER_PEERS": "1=one.example.com:4445, 2=two.example.com:4445", "OBA_CLUSTER_SNAPSHOT_INTERVAL": "77",
	}
	want := clusterConfig().Cluster
	want.Address, want.SnapshotInterval = "two.example.com:4445", 77
	config := ClusterConfig{Peers: []PeerConfig{{ID: 9, Addr: "old.example.com:4445"}}}
	testutil.NoError(t, config.ApplyEnvironment(func(name string) string { return variables[name] }))
	if !reflect.DeepEqual(config, want) {
		t.Errorf("config = %+v, want %+v", config, want)
	}

	for name, value := range map[string]string{
		"OBA_CLUSTER_ENABLED": "ture", "OBA_CLUSTER_JOIN": "maybe",
		"OBA_CLUSTER_PEERS": "node1:4445", "OBA_CLUSTER_SNAPSHOT_INTERVAL": "-1",
	} {
		err := new(ClusterConfig).ApplyEnvironment(func(asked string) string {
			if asked == name {
				return value
			}
			return ""
		})
		if !errors.Is(err, ErrInvalidBool) && !errors.Is(err, ErrInvalidNumber) {
			t.Errorf("%s=%s: error %v, want a refusal", name, value, err)
		}
	}
}
