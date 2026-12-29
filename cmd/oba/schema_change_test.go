package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func definesType(srv *LDAPServer, name string) bool {
	return srv.store.Data().Schema().GetAttributeType(name) != nil
}

func (c *serverCluster) waitForType(name string, want bool) {
	c.t.Helper()
	for id, s := range c.servers {
		waitFor(c.t, fmt.Sprintf("server %d: %s is defined: %v", id, name, want), func() bool { return definesType(s.LDAPServer, name) == want })
	}
}

func replaceFile(t *testing.T, file, text string) {
	t.Helper()
	testutil.NoError(t, os.WriteFile(file+".new", []byte(text), 0o600))
	testutil.NoError(t, os.Rename(file+".new", file))
}

// docs/ldap-design.md, "Fields": no server needs a restart, and it does not matter which
// server gets the request or has the file.
func TestSchemaChangesWithoutRestart(t *testing.T) {
	const kat = "attributeTypes: ( 1.3.6.1.4.1.99999.1.5 NAME 'kat' SYNTAX 1.3.6.1.4.1.1466.115.121.1.27 )\n"
	file := filepath.Join(t.TempDir(), "schema.ldif")
	replaceFile(t, file, string(testutil.Must(os.ReadFile(exampleSchemaFile))(t)))
	c := newServerCluster(t, 3)
	c.configs[2].Directory.SchemaFile = file
	c.start(1, 2, 3)
	leader := c.leader()
	c.waitForType("sicilNo", true)

	follower := leader%3 + 1
	root := c.servers[follower].backend.As(rootDN)
	testutil.NoError(t, root.AddField(t.Context(), schema.Field{Name: "kanGrubu", Type: "text", Class: "companyEmployee"}))
	c.waitForType("kanGrubu", true)
	worker := employee("worker")
	worker["kanGrubu"] = []string{"0 Rh+"}
	code, reason := c.root(leader).addWithReason("uid=worker,"+usersDN, worker)
	testutil.Equal(t, "add with the new field: "+reason, code, ldap.ResultSuccess)

	oid := root.Schema().GetAttributeType("kanGrubu").OID
	err := root.RemoveDefinition(t.Context(), oid)
	testutil.Equal(t, "the follower tells the number of entries", errors.Is(err, schema.ErrInUse) && err.Error() == schema.ErrInUse.Error()+", number of entries: 1", true)
	c.checkEqual()
	c.waitForType("kanGrubu", true)
	testutil.Equal(t, "delete", c.root(follower).delete("uid=worker,"+usersDN), ldap.ResultSuccess)
	testutil.NoError(t, root.RemoveDefinition(t.Context(), oid))
	c.waitForType("kanGrubu", false)

	// A wrong file changes nothing, and the server still sees the next one.
	replaceFile(t, file, "attributeTypes: ( broken\n")
	time.Sleep(time.Second) // The server reads the file 0.3 seconds after the change.
	replaceFile(t, file, kat)
	c.waitForType("kat", true)
	c.waitForType("sicilNo", true) // A file only adds.
}

// docs/ldap-design.md, "LDIF Files": the restore knows a field that no file defines.
func TestLDIFKeepsTheOwnSchema(t *testing.T) {
	cfg := directoryConfig()
	cfg.Storage.DataDir = newDataDir(t)
	open := func(cfg *config.Config, fn func(srv *LDAPServer)) {
		srv := testutil.Must(newOfflineServer(cfg, cfg.Storage.DataDir))(t)
		fn(srv)
		testutil.NoError(t, srv.discard())
	}
	worker := employee("worker")
	worker["sicilNo"] = []string{"4711"}
	open(cfg, func(srv *LDAPServer) {
		testutil.NoError(t, srv.backend.As(rootDN).AddField(t.Context(), schema.Field{Name: "sicilNo", Type: "text", Class: "companyEmployee"}))
		code, reason := connectAs(t, srv, rootDN, rootPW).addWithReason("uid=worker,"+usersDN, worker)
		testutil.Equal(t, "add: "+reason, code, ldap.ResultSuccess)
	})
	file := filepath.Join(t.TempDir(), "data.ldif")
	stats := testutil.Must(exportLDIF(cfg, file, exportOptions{}))(t)

	restored := *cfg
	restored.Storage.DataDir = filepath.Join(t.TempDir(), "new")
	entries := testutil.Must(importLDIF(&restored, file, backup.LDIFOptions{}))(t)
	testutil.Equal(t, "restored entries", uint64(entries), stats.EntryCount)
	open(&restored, func(srv *LDAPServer) {
		if got := storedAttribute(t, srv, "uid=worker,"+usersDN, "sicilNo"); len(got) != 1 || got[0] != "4711" {
			t.Errorf("sicilNo = %q, want 4711", got)
		}
		testutil.Equal(t, "the field is known", definesType(srv, "sicilNo"), true)
	})

	testutil.Must(exportLDIF(cfg, file+".user", exportOptions{userAttributes: true}))(t)
	testutil.NoError(t, backup.ReadLDIFFile(file+".user", backup.LDIFOptions{}, func(record backup.LDIFRecord) error {
		testutil.Equal(t, "the file for another server has the schema", record.DN == "cn=subschema", false)
		return nil
	}))
}
