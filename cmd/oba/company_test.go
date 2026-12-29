package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	companyDir   = "../../examples/company/"
	companyUsers = "ou=users,dc=example,dc=com"
	helpdeskDN   = "uid=tolga.acar,ou=information-technology," + companyUsers
	hrDN         = "uid=berk.gunes,ou=human-resources," + companyUsers
	developerDN  = "uid=ayse.celik,ou=engineering," + companyUsers
	formerDN     = "uid=volkan.eren,ou=sales," + companyUsers
	mailRelayDN  = "cn=mail-relay,ou=services,dc=example,dc=com"
	monitoringDN = "cn=monitoring,ou=services,dc=example,dc=com"
	backupDN     = "cn=backup,ou=services,dc=example,dc=com"
)

func companyEntries(t *testing.T) []*storage.Entry {
	t.Helper()
	var entries []*storage.Entry
	testutil.NoError(t, backup.ReadLDIFFile(companyDir+"company.ldif", backup.LDIFOptions{}, func(record backup.LDIFRecord) error {
		entry := storage.NewEntry(record.DN)
		for _, attribute := range record.Attributes {
			entry.AddAttributeValue(strings.ToLower(attribute.Name), attribute.Value)
		}
		entries = append(entries, entry)
		return nil
	}))
	if len(entries) == 0 {
		t.Fatal("the LDIF file has no entries")
	}
	return entries
}

func firstValue(entry *storage.Entry, name string) string {
	values := toStrings(entry.GetAttribute(strings.ToLower(name)))
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// newCompanyServer returns a server with the example company and its rules, and
// the passwords of all accounts by DN. It runs the test in parallel, because
// hashing all passwords takes seconds.
func newCompanyServer(t *testing.T) (*LDAPServer, map[string]string) {
	t.Helper()
	t.Parallel()
	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN = "dc=example,dc=com"
	cfg.Directory.RootDN = rootDN
	cfg.Directory.RootPassword = rootPW
	cfg.Logging.Level = "error"
	cfg.Security.AllowPlaintextBind = true
	cfg.ACLFile = companyDir + "acl.yaml"
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	t.Cleanup(func() { testutil.NoError(t, srv.discard()) })

	passwords := make(map[string]string)
	root := srv.backend.As(rootDN)
	for _, stored := range companyEntries(t) {
		entry := backend.NewEntry(stored.DN)
		for name, values := range stored.Attributes {
			entry.SetAttribute(name, toStrings(values)...)
		}
		if err := root.Add(entry); err != nil {
			t.Fatalf("add %s: %v", stored.DN, err)
		}
		if secret := firstValue(stored, "userPassword"); secret != "" {
			passwords[stored.DN] = secret
		}
	}
	return srv, passwords
}

// Every reference and number of the company must be usable by an application:
// managers, owners and members exist, and each identifier belongs to one entry.
func TestCompanyIsConsistent(t *testing.T) {
	entries := companyEntries(t)
	dns := make(map[string]bool, len(entries))
	for _, entry := range entries {
		dns[entry.DN] = true
	}
	taken := make(map[string]string)
	for _, entry := range entries {
		for _, name := range []string{"manager", "owner", "member"} {
			for _, dn := range toStrings(entry.GetAttribute(name)) {
				if !dns[dn] {
					t.Errorf("%s of %s does not exist: %s", name, entry.DN, dn)
				}
			}
		}
		for _, name := range []string{"uid", "uidNumber", "employeeNumber", "mail", "mobile", "ipHostNumber", "macAddress", "userPassword"} {
			value := firstValue(entry, name)
			if value == "" {
				continue
			}
			if other := taken[name+value]; other != "" {
				t.Errorf("%s and %s share %s %s", other, entry.DN, name, value)
			}
			taken[name+value] = entry.DN
		}
	}
}

// The README is the list of accounts that a person reads.
func TestCompanyReadmeListsEveryAccount(t *testing.T) {
	readme := string(testutil.Must(os.ReadFile(companyDir + "README.md"))(t))
	policy := &password.Policy{
		Enabled: true, MinLength: 8,
		RequireUppercase: true, RequireLowercase: true, RequireDigit: true,
	}
	accounts := 0
	for _, entry := range companyEntries(t) {
		secret := firstValue(entry, "userPassword")
		if secret == "" {
			continue
		}
		accounts++
		name := entry.DN
		if uid := firstValue(entry, "uid"); uid != "" {
			name = uid
		}
		listed := slices.ContainsFunc(strings.Split(readme, "\n"), func(line string) bool {
			return strings.Contains(line, "`"+name+"`") && strings.Contains(line, "`"+secret+"`")
		})
		if !listed {
			t.Errorf("the README does not list %s with its password", name)
		}
		if err := policy.Validate(secret); err != nil {
			t.Errorf("password of %s: %v", name, err)
		}
	}
	testutil.Equal(t, "accounts", accounts, 35)
}

func TestCompanyLogins(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	for dn, secret := range passwords {
		want := ldap.ResultSuccess
		if dn == formerDN {
			want = ldap.ResultInvalidCredentials
		}
		testutil.Equal(t, "login of "+dn, connect(t, srv).bind(dn, secret), want)
	}
	testutil.Equal(t, "login with the password of another person",
		connect(t, srv).bind(developerDN, passwords[hrDN]), ldap.ResultInvalidCredentials)
}

// companyClient logs in as an account of the company.
func companyClient(t *testing.T, srv *LDAPServer, passwords map[string]string, dn string) *ldapClient {
	t.Helper()
	return connectAs(t, srv, dn, passwords[dn])
}

func checkStored(t *testing.T, srv *LDAPServer, dn, name, want string) {
	t.Helper()
	if got := storedAttribute(t, srv, dn, name); !slices.Equal(got, []string{want}) {
		t.Errorf("%s of %s = %v, want %s", name, dn, got, want)
	}
}

// The table "Access Rules" of the README promises these rights.
func TestCompanyWriteRights(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	helpdesk := companyClient(t, srv, passwords, helpdeskDN)
	hr := companyClient(t, srv, passwords, hrDN)
	developer := companyClient(t, srv, passwords, developerDN)
	relay := companyClient(t, srv, passwords, mailRelayDN)

	tests := []struct {
		who       string
		client    *ldapClient
		dn        string
		attribute string
		want      ldap.ResultCode
	}{
		{"helpdesk", helpdesk, developerDN, "title", ldap.ResultInsufficientAccessRights},
		{"helpdesk", helpdesk, mailRelayDN, "userPassword", ldap.ResultInsufficientAccessRights},
		{"human resources", hr, developerDN, "title", ldap.ResultSuccess},
		{"human resources", hr, developerDN, "userPassword", ldap.ResultInsufficientAccessRights},
		{"human resources", hr, developerDN, "obaDisabled", ldap.ResultInsufficientAccessRights},
		{"developer", developer, developerDN, "mobile", ldap.ResultSuccess},
		{"developer", developer, developerDN, "employeeNumber", ldap.ResultInsufficientAccessRights},
		{"developer", developer, developerDN, "obaDisabled", ldap.ResultInsufficientAccessRights},
		{"developer", developer, hrDN, "mobile", ldap.ResultInsufficientAccessRights},
		{"mail relay", relay, developerDN, "mail", ldap.ResultInsufficientAccessRights},
	}
	for i, tt := range tests {
		t.Run(fmt.Sprintf("%s writes %s of %s", tt.who, tt.attribute, tt.dn), func(t *testing.T) {
			before := storedAttribute(t, srv, tt.dn, strings.ToLower(tt.attribute))
			value := fmt.Sprintf("+90 555 100 00 %02d", i) // valid also as a title
			testutil.Equal(t, "result", tt.client.replace(tt.dn, tt.attribute, value), tt.want)
			if tt.want == ldap.ResultSuccess {
				checkStored(t, srv, tt.dn, strings.ToLower(tt.attribute), value)
			} else if after := storedAttribute(t, srv, tt.dn, strings.ToLower(tt.attribute)); !slices.Equal(before, after) {
				t.Errorf("the refused change stored %v", after)
			}
		})
	}
	testutil.Equal(t, "human resources deletes a person", hr.delete(developerDN), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "helpdesk deletes a person", helpdesk.delete(developerDN), ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "the person can log in", connect(t, srv).bind(developerDN, passwords[developerDN]), ldap.ResultSuccess)
}

func TestCompanyHelpdeskManagesAccounts(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	helpdesk := companyClient(t, srv, passwords, helpdeskDN)
	const newSecret = "Yeni-Parola-2027!"

	testutil.Equal(t, "reset a password", helpdesk.replace(developerDN, "userPassword", newSecret), ldap.ResultSuccess)
	testutil.Equal(t, "login with the new password", connect(t, srv).bind(developerDN, newSecret), ldap.ResultSuccess)
	testutil.Equal(t, "login with the old password",
		connect(t, srv).bind(developerDN, passwords[developerDN]), ldap.ResultInvalidCredentials)

	testutil.Equal(t, "disable an account", helpdesk.replace(developerDN, "obaDisabled", "TRUE"), ldap.ResultSuccess)
	testutil.Equal(t, "login while disabled", connect(t, srv).bind(developerDN, newSecret), ldap.ResultInvalidCredentials)
	testutil.Equal(t, "enable an account", helpdesk.replace(developerDN, "obaDisabled", "FALSE"), ldap.ResultSuccess)
	testutil.Equal(t, "login after enable", connect(t, srv).bind(developerDN, newSecret), ldap.ResultSuccess)
}

// allEntries is the size of the loaded directory. The server creates the base,
// ou=users and ou=groups.
func allEntries(t *testing.T) int {
	t.Helper()
	return len(companyEntries(t)) + 3
}

// searchCompany returns everything that the client finds. Nobody may read a
// password.
func searchCompany(t *testing.T, c *ldapClient) map[string]foundEntry {
	t.Helper()
	entries, code := c.search(searchOptions{})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	for _, entry := range entries {
		if entry.attributes["userPassword"] != nil {
			t.Fatalf("the client reads the password of %s", entry.dn)
		}
	}
	return entries
}

func TestCompanyServicesReadOnlyWhatTheyNeed(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	found, code := connect(t, srv).search(searchOptions{})
	testutil.Equal(t, "anonymous search", code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "entries for anonymous", len(found), 0)
	testutil.Equal(t, "entries for backup",
		len(searchCompany(t, companyClient(t, srv, passwords, backupDN))), allEntries(t))

	monitored := searchCompany(t, companyClient(t, srv, passwords, monitoringDN))
	if _, ok := monitored["dc=example,dc=com"]; !ok || len(monitored) != 1 {
		t.Errorf("monitoring finds %d entries, want only the base entry", len(monitored))
	}

	addresses := searchCompany(t, companyClient(t, srv, passwords, mailRelayDN))
	if names := addresses[developerDN].names(); !slices.Equal(names, []string{"cn", "mail", "objectClass", "uid"}) {
		t.Errorf("the mail relay reads %v", names)
	}
	for dn := range addresses {
		if !strings.HasSuffix(dn, companyUsers) {
			t.Errorf("the mail relay finds %s", dn)
		}
	}

}

func TestCompanyPeopleDoNotReadPrivateNumbers(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	seen := searchCompany(t, companyClient(t, srv, passwords, developerDN))
	testutil.Equal(t, "entries for a person without the service accounts", len(seen), allEntries(t)-6)
	if seen[hrDN].attributes["mobile"] != nil || seen[hrDN].attributes["employeeNumber"] != nil {
		t.Errorf("a person reads private numbers of a colleague: %v", seen[hrDN].names())
	}
	if seen[hrDN].attributes["telephoneNumber"] == nil || seen[developerDN].attributes["mobile"] == nil {
		t.Error("a person cannot read the office number of a colleague or the own mobile number")
	}
	if searchCompany(t, companyClient(t, srv, passwords, hrDN))[developerDN].attributes["mobile"] == nil {
		t.Error("human resources cannot read the mobile number of a person")
	}
}

// Names with Turkish letters must come back as they were stored and be found.
func TestCompanyKeepsTurkishNames(t *testing.T) {
	srv, passwords := newCompanyServer(t)
	c := companyClient(t, srv, passwords, hrDN)
	entries, code := c.search(searchOptions{equal: [2]string{"cn", "Ayşe Çelik"}})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	if len(entries) != 1 || !slices.Equal(entries[developerDN].attributes["cn"], []string{"Ayşe Çelik"}) {
		t.Errorf("found %v, want only Ayşe Çelik", entries)
	}
}

func TestCompanyRulesAreValid(t *testing.T) {
	rules := testutil.Must(acl.LoadFromFile(companyDir + "acl.yaml"))(t)
	for _, err := range acl.ValidateConfig(rules) {
		t.Errorf("invalid rule: %v", err)
	}
}
