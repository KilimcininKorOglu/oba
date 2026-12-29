package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	employeeDN = "uid=Ayşe.Çelik," + usersDN
	uuidLine   = "entryUUID: 597ae2f6-16a6-1027-98f4-d28b5365dc14\n" // RFC 4530, 2.1
	topRecord  = "dn: dc=example,dc=com\nobjectClass: domain\ndc: example\n\n"
	userRecord = "dn: ou=users,dc=example,dc=com\nobjectClass: organizationalUnit\nou: users\n"
)

// testSite is a server with its files.
type testSite struct {
	t      *testing.T
	config string
	cfg    *config.Config
}

// newSite returns a server with an encrypted database and own attribute types.
func newSite(t *testing.T, key string) testSite {
	t.Helper()
	dir := t.TempDir()
	keyFile, file := filepath.Join(dir, "key"), filepath.Join(dir, "config.yaml")
	testutil.NoError(t, os.WriteFile(keyFile, []byte(hex.EncodeToString([]byte(strings.Repeat(key, 32)))), 0o600))
	schemaFile := testutil.Must(filepath.Abs(exampleSchemaFile))(t)
	testutil.NoError(t, os.WriteFile(file, fmt.Appendf(nil, `server:
  address: ""
directory:
  baseDN: "dc=example,dc=com"
  rootDN: %q
  rootPassword: %q
  schemaFile: %q
storage:
  dataDir: %q
security:
  allowPlaintextBind: true
  encryption:
    enabled: true
    keyFile: %q
logging:
  level: "error"
`, rootDN, rootPW, filepath.ToSlash(schemaFile), filepath.ToSlash(filepath.Join(dir, "data")), filepath.ToSlash(keyFile)), 0o600))
	return testSite{t, file, testutil.Must(config.LoadConfig(file))(t)}
}

// run opens the server for the time of fn.
func (s testSite) run(fn func(srv *LDAPServer)) {
	s.t.Helper()
	srv := testutil.Must(newOfflineServer(s.cfg, s.cfg.Storage.DataDir))(s.t)
	testutil.NoError(s.t, srv.setupSchemaFile())
	srv.addDefinitions(srv.definitions)
	fn(srv)
	testutil.NoError(s.t, srv.discard())
}

// fill makes entries with everything that a text file could lose.
func (s testSite) fill() {
	s.t.Helper()
	s.run(func(srv *LDAPServer) {
		root := connectAs(s.t, srv, rootDN, rootPW)
		attributes := employee("Ayşe.Çelik")
		maps.Copy(attributes, map[string][]string{
			"userPassword": {userSecret}, "description": {" both ends ", "two\nlines", "<file:///etc/passwd", ":colon", "plain"},
			"jpegPhoto": {"\xff\xd8\x00\x01"}, "title;lang-ja": {"営業部"}, "street": {"No: 5"},
		})
		code, reason := root.addWithReason(employeeDN, attributes)
		testutil.Equal(s.t, "add: "+reason, code, ldap.ResultSuccess)
		testutil.Equal(s.t, "add bob", root.add(bobDN, userAttributes("bob")), ldap.ResultSuccess)
		testutil.Equal(s.t, "disable bob", root.replace(bobDN, "obaDisabled", "TRUE"), ldap.ResultSuccess)
		testutil.Equal(s.t, "delete a base entry", root.delete(groupsDN), ldap.ResultSuccess)
	})
}

// content returns all entries without the attribute that belongs to one database.
func (s testSite) content(srv *LDAPServer) map[string]foundEntry {
	entries := entriesOf(s.t, srv)
	for _, entry := range entries {
		delete(entry.attributes, "obaChangeIndex")
	}
	return entries
}

// docs/security.md, Key Rotation: the export and the restore bring every entry into a
// database with another key. The users keep their passwords, their identity and their
// state, and a base entry that somebody deleted does not come back.
func TestLDIFMovesTheWholeDirectory(t *testing.T) {
	for _, compress := range []string{"-compress=false", "-compress"} {
		from, to := newSite(t, "a"), newSite(t, "b")
		from.fill()
		file := filepath.Join(t.TempDir(), "data.ldif")
		testutil.Equal(t, "backup", backupCmd([]string{"-config", from.config, "-format", "ldif", "-output", file, "-no-timestamp", compress}), 0)
		testutil.Equal(t, "restore", restoreCmd([]string{"-config", to.config, "-format", "ldif", "-input", file}), 0)

		var want map[string]foundEntry
		from.run(func(srv *LDAPServer) { want = from.content(srv) })
		testutil.Equal(t, "entries", len(want), 4)
		to.run(func(srv *LDAPServer) {
			if got := to.content(srv); !reflect.DeepEqual(got, want) {
				t.Errorf("entries = %v, want %v", got, want)
			}
			testutil.NoError(t, srv.backend.Bind(employeeDN, userSecret))
			testutil.Equal(t, "login of the closed account", srv.backend.Bind(bobDN, userSecret) != nil, true)
			testutil.Equal(t, "delete", connectAs(t, srv, rootDN, rootPW).delete(bobDN), ldap.ResultSuccess)
		})
		left := testutil.Must(filepath.Glob(filepath.Join(to.cfg.Storage.DataDir, ".restore-*")))(t)
		testutil.Equal(t, "directories of the restore", len(left), 0)
		info := testutil.Must(os.Stat(file))(t)
		testutil.Equal(t, "rights of others on the file with the hashes", info.Mode().Perm()&0o077, 0)
	}
}

// docs/backup-restore.md: with -user-attributes a client can add the entries to another
// server.
func TestLDIFForAnotherServer(t *testing.T) {
	from := newSite(t, "a")
	from.fill()
	file := filepath.Join(t.TempDir(), "users.ldif")
	testutil.Equal(t, "backup", backupCmd([]string{
		"-config", from.config, "-format", "ldif", "-output", file, "-no-timestamp", "-user-attributes", "-base-dn", "OU=Users, dc=example,dc=com",
	}), 0)

	newSite(t, "b").run(func(srv *LDAPServer) {
		root := connectAs(t, srv, rootDN, rootPW)
		testutil.Equal(t, "delete the empty ou=users", root.delete(usersDN), ldap.ResultSuccess)
		var dns []string
		testutil.NoError(t, backup.ReadLDIFFile(file, backup.LDIFOptions{}, func(record backup.LDIFRecord) error {
			dns = append(dns, record.DN)
			code, reason := root.addWithReason(record.DN, entryOf(record).Attributes)
			testutil.Equal(t, "add "+record.DN+": "+reason, code, ldap.ResultSuccess)
			return nil
		}))
		testutil.Equal(t, "entries", len(dns), 3)
		testutil.Equal(t, "first entry", dns[0], usersDN)
		testutil.NoError(t, srv.backend.Bind(employeeDN, userSecret))
	})
}

// An export of a name that does not exist is a mistake, not an empty backup. A flag
// without a meaning for the format is one too.
func TestWrongBackupMakesNoFile(t *testing.T) {
	from := newSite(t, "a")
	from.fill()
	for name, args := range map[string][]string{
		"no such entry":  {"-format", "ldif", "-base-dn", "ou=missing,dc=example,dc=com"},
		"no DN":          {"-format", "ldif", "-base-dn", "missing"},
		"incremental":    {"-format", "ldif", "-incremental"},
		"native base DN": {"-base-dn", usersDN},
		"unknown format": {"-format", "xml"},
		"argument":       {"-format", "ldif", "extra"},
	} {
		file := filepath.Join(t.TempDir(), "data.ldif")
		testutil.Equal(t, name, backupCmd(append([]string{"-config", from.config, "-output", file, "-no-timestamp"}, args...)), 1)
		_, err := os.Stat(file)
		testutil.Equal(t, name+": no file", errors.Is(err, os.ErrNotExist), true)
	}
}

// docs/backup-restore.md: a file with one error restores nothing.
func TestWrongLDIFRestoresNothing(t *testing.T) {
	const alice = "\ndn: " + aliceDN + "\nobjectClass: inetOrgPerson\ncn: Alice\nsn: Smith\n"
	for name, tt := range map[string]struct {
		text string
		want error
	}{
		"nothing":                 {"version: 1\n", backend.ErrNothingToRestore},
		"wrong line at the end":   {topRecord + userRecord + "\nnonsense\n", backup.ErrInvalidLDIF},
		"changes":                 {topRecord + "dn: " + usersDN + "\nchangetype: add\nobjectClass: organizationalUnit\n", backup.ErrLDIFChanges},
		"another file":            {topRecord + userRecord + "description:< file:///etc/passwd\n", backup.ErrLDIFURL},
		"no parent":               {topRecord + alice, backend.ErrNoParent},
		"two entries at the top":  {topRecord + "dn: dc=example,dc=org\nobjectClass: domain\ndc: example\n", backend.ErrNoParent},
		"an entry twice":          {topRecord + userRecord + "\n" + userRecord, backend.ErrEntryExists},
		"the top twice":           {topRecord + topRecord, backend.ErrEntryExists},
		"a UUID twice":            {topRecord + userRecord + uuidLine + alice + strings.ReplaceAll(uuidLine, "dc14", "DC14"), backend.ErrSameUUID},
		"a wrong UUID":            {topRecord + userRecord + "entryUUID: 1\n", backend.ErrInvalidValue},
		"two UUIDs":               {topRecord + userRecord + uuidLine + "entryUUID: 597ae2f6-16a6-1027-98f4-d28b5365dc15\n", backend.ErrInvalidValue},
		"a wrong time":            {topRecord + userRecord + "createTimestamp: yesterday\n", backend.ErrInvalidValue},
		"a wrong creator":         {topRecord + userRecord + "creatorsName: nobody\n", backend.ErrInvalidValue},
		"a second UUID by option": {topRecord + userRecord + strings.ReplaceAll(uuidLine, ":", ";x-old:"), backend.ErrReadOnlyAttribute},
		"an unknown attribute":    {topRecord + userRecord + "telefonNumber: 1\n", backend.ErrUndefinedAttribute},
		"no surname":              {topRecord + userRecord + strings.ReplaceAll(alice, "sn: Smith\n", ""), schema.ErrObjectClass},
		"no DN":                   {topRecord + "dn: users\nou: users\n", backend.ErrInvalidDN},
		"an empty DN":             {topRecord + "dn:\nou: users\n", backend.ErrInvalidDN},
		"a plain old password":    {topRecord + userRecord + alice + "pwdHistory: 20200101000000Z#1.3.6.1.4.1.1466.115.121.1.40#5#plain\n", backend.ErrInvalidValue},
		"a cut old password":      {topRecord + userRecord + alice + "pwdHistory: 20200101000000Z#1.3.6.1.4.1.1466.115.121.1.40#53#" + presetHash + "\n", backend.ErrInvalidValue},
		"two password times":      {topRecord + userRecord + alice + "pwdChangedTime: 20200101000000Z\npwdChangedTime: 20210101000000Z\n", backend.ErrInvalidValue},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := directoryConfig()
			cfg.Storage.DataDir = t.TempDir()
			file := filepath.Join(t.TempDir(), "data.ldif")
			testutil.NoError(t, os.WriteFile(file, []byte(tt.text), 0o600))
			_, err := importLDIF(cfg, file, backup.LDIFOptions{})
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			testutil.Equal(t, "files in the data directory", len(testutil.Must(os.ReadDir(cfg.Storage.DataDir))(t)), 0)
		})
	}
}

// docs/backup-restore.md: the restore never mixes with present data.
func TestLDIFRestoreKeepsThePresentDatabase(t *testing.T) {
	dir, file := newDataDir(t), filepath.Join(t.TempDir(), "data.ldif")
	testutil.NoError(t, os.WriteFile(file, []byte(topRecord), 0o600))
	files := func() map[string]string {
		content := make(map[string]string)
		for _, entry := range testutil.Must(os.ReadDir(dir))(t) {
			content[entry.Name()] = string(testutil.Must(os.ReadFile(filepath.Join(dir, entry.Name())))(t))
		}
		return content
	}
	before := files()
	testutil.Equal(t, "restore", restoreCmd([]string{"-data-dir", dir, "-format", "ldif", "-input", file}), 1)
	testutil.Equal(t, "the files are the same", maps.Equal(files(), before), true)
}

// A file of another LDAP server has no attributes of this one, and can have a password
// in plain text. The server adds what is missing and never stores the password so.
func TestLDIFOfAnotherServer(t *testing.T) {
	cfg := directoryConfig()
	cfg.Storage.DataDir = filepath.Join(t.TempDir(), "new")
	file := filepath.Join(t.TempDir(), "data.ldif")
	testutil.NoError(t, os.WriteFile(file, []byte(topRecord+userRecord+"structuralObjectClass: country\nobaChangeIndex: 99\n"+
		"\ndn: "+aliceDN+"\nobjectClass: inetOrgPerson\ncommonName: Alice\nCN: Al\nsurname: Smith\nuserPassword: "+userSecret+"\n"), 0o600))
	testutil.Equal(t, "entries", testutil.Must(importLDIF(cfg, file, backup.LDIFOptions{}))(t), 3)

	srv := testutil.Must(newOfflineServer(cfg, cfg.Storage.DataDir))(t)
	testutil.NoError(t, srv.backend.Bind(aliceDN, userSecret))
	entry := testutil.Must(srv.backend.GetEntry(aliceDN))(t)
	testutil.Equal(t, "cn", len(entry.Attributes["cn"]), 2)
	testutil.Equal(t, "uid from the name", string(entry.Attributes["uid"][0]), "alice")
	testutil.Equal(t, "password", strings.HasPrefix(string(entry.Attributes["userpassword"][0]), "{PBKDF2-SHA512}"), true)
	testutil.Equal(t, "entryUUID", len(entry.Attributes["entryuuid"]), 1)
	users := testutil.Must(srv.backend.GetEntry(usersDN))(t)
	testutil.Equal(t, "structural class", string(users.Attributes["structuralobjectclass"][0]), "organizationalUnit")
	testutil.NoError(t, srv.discard())
}

// More entries than one command of the replicated log takes.
func TestLDIFOfALargeDirectory(t *testing.T) {
	const count = 2500
	cfg := directoryConfig()
	cfg.Storage.DataDir = t.TempDir()
	file := filepath.Join(t.TempDir(), "data.ldif")
	var text strings.Builder
	text.WriteString(topRecord + userRecord)
	for i := range count {
		testutil.Must(fmt.Fprintf(&text, "\ndn: uid=user%d,%s\nobjectClass: inetOrgPerson\ncn: User\nsn: %d\n", i, usersDN, i))(t)
	}
	testutil.NoError(t, os.WriteFile(file, []byte(text.String()), 0o600))
	testutil.Equal(t, "entries", testutil.Must(importLDIF(cfg, file, backup.LDIFOptions{}))(t), count+2)

	again := filepath.Join(t.TempDir(), "again.ldif")
	stats := testutil.Must(exportLDIF(cfg, again, exportOptions{}))(t)
	testutil.Equal(t, "exported entries", stats.EntryCount, uint64(count+2))
}
