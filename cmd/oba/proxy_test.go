package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// Tests of RFC 4370. The rules that the RFC leaves open are in docs/ldap-design.md,
// "Work in the Name of Another User". Bob stands for the program and alice for the
// user in whose name it works.

const proxyControl = "2.16.840.1.113730.3.4.18"

// actingAs asks for the rights of the user with the DN, or of an anonymous one.
func actingAs(dn string) ldap.Control {
	identity := []byte{}
	if dn != "" {
		identity = []byte("dn:" + dn)
	}
	return ldap.Control{OID: proxyControl, Criticality: true, Value: identity}
}

func proxyRule(target, subject string) config.ACLRuleConfig {
	return config.ACLRuleConfig{Target: target, Subject: subject, Rights: []string{"proxy"}}
}

// proxyRules let bob work in the name of alice, who manages the users.
func proxyRules() []config.ACLRuleConfig {
	return append([]config.ACLRuleConfig{
		proxyRule(aliceDN, bobDN),
		{Target: usersDN, Subject: aliceDN, Rights: []string{"all"}},
	}, exampleRules()...)
}

func (c *ldapClient) extendedAs(dn, oid string, value []byte) extendedResult {
	c.t.Helper()
	c.sendExtended(oid, value, actingAs(dn))
	return c.receiveExtended()
}

func addCarolStep() step { return addStep(carolDN, userAttributes("carol")) }

func compareStep(dn, attribute, value string) step {
	return step{tag: ldap.ApplicationCompareRequest, op: &ldap.CompareRequest{DN: dn, Attribute: attribute, Value: []byte(value)}}
}

// RFC 4370, 3: the operation has the rights of the other user. The program has none
// of them itself.
func TestProgramHasTheRightsOfTheUser(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	bob := connectAs(t, srv, bobDN, userSecret)
	renamed := "uid=dave," + usersDN
	for _, tt := range []struct {
		name string
		step
		want ldap.ResultCode
	}{
		{"compare", compareStep(aliceDN, "sn", "smith"), ldap.ResultCompareTrue},
		{"add", addCarolStep(), ldap.ResultSuccess},
		{"modify", replaceStep(carolDN, "mail", "new@example.com"), ldap.ResultSuccess},
		{"rename", renameStep(carolDN, "uid=dave"), ldap.ResultSuccess},
		{"delete", deleteStep(renamed), ldap.ResultSuccess},
	} {
		before := entriesOf(t, srv)
		code, _ := bob.changed(tt.tag, tt.op)
		testutil.Equal(t, tt.name+" with the own rights", code, ldap.ResultInsufficientAccessRights)
		checkEntries(t, srv, before)

		code, _ = bob.changed(tt.tag, tt.op, actingAs(aliceDN))
		testutil.Equal(t, tt.name+" as alice", code, tt.want)
		if entry, found := entriesOf(t, srv)[carolDN]; found {
			testutil.Equal(t, tt.name+": author", strings.Join(entry.attributes["modifiersName"], " "), aliceDN)
		}
	}
	testutil.Equal(t, "user of the next request", bob.user(), "dn:"+bobDN)
}

// docs/cluster-design.md: the leader checks the rights of a change that another
// server took. It must know the user, and not the program.
func TestProgramWorksOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	leader := c.leader()
	root := c.root(leader)
	testutil.Equal(t, "add alice", root.add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	testutil.Equal(t, "add bob", root.add(bobDN, userAttributes("bob")), ldap.ResultSuccess)
	testutil.NoError(t, c.servers[leader].aclManager.Change(acl.InsertRule(acl.NewACL(aliceDN, bobDN, acl.Proxy), 0)))
	c.checkEqual()

	for id, s := range c.servers {
		bob := connectAs(t, s.LDAPServer, bobDN, userSecret)
		before := entriesOf(t, s.LDAPServer)
		for dn, want := range map[string]ldap.ResultCode{aliceDN: ldap.ResultInsufficientAccessRights, rootDN: ldap.ResultAuthorizationDenied} {
			own := replaceStep(bobDN, "mail", "new@example.com")
			code, _ := bob.changed(own.tag, own.op, actingAs(dn))
			testutil.Equal(t, fmt.Sprintf("server %d: mail of bob as %s", id, dn), code, want)
		}
		checkEntries(t, s.LDAPServer, before)

		address := fmt.Sprintf("alice%d@example.com", id)
		mail := replaceStep(aliceDN, "mail", address)
		code, _ := bob.changed(mail.tag, mail.op, actingAs(aliceDN))
		testutil.Equal(t, fmt.Sprintf("server %d: mail of alice", id), code, ldap.ResultSuccess)
		entry := entriesOf(t, s.LDAPServer)[aliceDN].attributes
		testutil.Equal(t, "mail and author", fmt.Sprint(entry["mail"], entry["modifiersName"]), "["+address+"] ["+aliceDN+"]")
		c.checkEqual()
	}
}

// The rights of the program do not come on top of those of the user.
func TestProgramLosesItsOwnRights(t *testing.T) {
	srv := newDirectoryServer(t, append(exampleRules(), proxyRule(usersDN, bobDN)))
	bob, root := connectAs(t, srv, bobDN, userSecret), connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)

	mail := replaceStep(bobDN, "mail", "new@example.com")
	code, _ := bob.changed(mail.tag, mail.op, actingAs(aliceDN))
	testutil.Equal(t, "own mail as alice", code, ldap.ResultInsufficientAccessRights)
	code, _ = root.changed(mail.tag, mail.op, actingAs(aliceDN))
	testutil.Equal(t, "root as alice", code, ldap.ResultInsufficientAccessRights)
	checkEntries(t, srv, before)

	// An anonymous user finds only entries of users with an allowed attribute.
	byMail := searchOptions{filter: present("mail"), base: usersDN}
	testutil.Equal(t, "own search", len(bob.searchWith(searchOptions{}).dns), 5)
	hidden := bob.searchWith(searchOptions{filter: present("sn"), base: usersDN}, actingAs(""))
	testutil.Equal(t, "hidden attribute as anonymous", len(hidden.dns), 0)
	anonymous := connect(t, srv).searchWith(byMail)
	proxied := bob.searchWith(byMail, actingAs(""))
	testutil.Equal(t, "search as anonymous", fmt.Sprint(proxied.code, proxied.entries), fmt.Sprint(anonymous.code, anonymous.entries))
}

// RFC 4532, 2.2 and 4: the answer is the identity of the operation.
func TestWhoAmIForAnotherUser(t *testing.T) {
	srv := newDirectoryServer(t, append(exampleRules(), proxyRule(aliceDN, bobDN)))
	bob, root := connectAs(t, srv, bobDN, userSecret), connectAs(t, srv, rootDN, rootPW)
	for _, tt := range []struct {
		name   string
		client *ldapClient
		dn     string
		want   string
	}{
		{"alice", bob, aliceDN, "dn:" + aliceDN},
		{"other spelling", bob, "UID=Alice, OU=users,dc=example,dc=com", "dn:" + aliceDN},
		{"itself", bob, bobDN, "dn:" + bobDN},
		{"anonymous", bob, "", ""},
		{"root as alice", root, aliceDN, "dn:" + aliceDN},
		{"root as root", root, rootDN, "dn:" + rootDN},
	} {
		result := tt.client.extendedAs(tt.dn, whoAmI, nil)
		testutil.Equal(t, tt.name, result.code, ldap.ResultSuccess)
		testutil.Equal(t, tt.name+": identity", string(result.value), tt.want)
	}
}

// RFC 4370, 3 and 5: every identity that the program may not use gives the same
// answer, so the answer does not tell which accounts exist.
func TestRefusedIdentities(t *testing.T) {
	deny := proxyRule(aliceDN, bobDN)
	deny.Deny = true
	all := config.ACLRuleConfig{Target: "*", Subject: bobDN, Rights: []string{"all"}}
	open := func(cfg *config.Config) { cfg.ACL.DefaultPolicy = "allow" }
	usersOfBob := []config.ACLRuleConfig{proxyRule("*", bobDN)}
	disable := func(root *ldapClient) ldap.ResultCode { return root.replace(aliceDN, "obaDisabled", "TRUE") }

	for _, tt := range []struct {
		name     string
		rules    []config.ACLRuleConfig
		option   func(*config.Config)
		prepare  func(root *ldapClient) ldap.ResultCode
		identity string
	}{
		{name: "no rule", identity: "dn:" + aliceDN},
		{name: "all is not enough", rules: []config.ACLRuleConfig{all}, identity: "dn:" + aliceDN},
		{name: "default policy allow", option: open, identity: "dn:" + aliceDN},
		{name: "rule for another user", rules: []config.ACLRuleConfig{proxyRule(carolDN, bobDN)}, identity: "dn:" + aliceDN},
		{name: "rule for another program", rules: []config.ACLRuleConfig{proxyRule(aliceDN, carolDN)}, identity: "dn:" + aliceDN},
		{name: "deny comes first", rules: append([]config.ACLRuleConfig{deny}, usersOfBob...), identity: "dn:" + aliceDN},
		{name: "root account", rules: usersOfBob, identity: "dn:" + rootDN},
		{name: "missing account", rules: usersOfBob, identity: "dn:" + carolDN},
		{name: "disabled account", rules: usersOfBob, prepare: disable, identity: "dn:" + aliceDN},
		{name: "no DN", rules: usersOfBob, identity: "dn:alice"},
		{name: "empty DN", rules: usersOfBob, identity: "dn:"},
		{name: "login name", rules: usersOfBob, identity: "u:alice"},
		{name: "DN without its prefix", rules: usersOfBob, identity: aliceDN},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var options []func(*config.Config)
			if tt.option != nil {
				options = append(options, tt.option)
			}
			srv := newDirectoryServer(t, append(tt.rules, exampleRules()...), options...)
			if tt.prepare != nil {
				testutil.Equal(t, "prepare", tt.prepare(connectAs(t, srv, rootDN, rootPW)), ldap.ResultSuccess)
			}
			before := entriesOf(t, srv)
			bob := connectAs(t, srv, bobDN, userSecret)
			control := ldap.Control{OID: proxyControl, Criticality: true, Value: []byte(tt.identity)}
			mail := replaceStep(aliceDN, "mail", "new@example.com")
			bob.send(mail.tag, testutil.Must(mail.op.Encode())(t), control)
			result := ber.NewBERDecoder(bob.receive().Operation.Data)
			testutil.Equal(t, "change", ldap.ResultCode(testutil.Must(result.ReadEnumerated())(t)), ldap.ResultAuthorizationDenied)
			testutil.Equal(t, "matched DN", string(testutil.Must(result.ReadOctetString())(t)), "")
			testutil.Equal(t, "message", string(testutil.Must(result.ReadOctetString())(t)), "the user may not work in the name of the other one")

			answer := bob.searchWith(searchOptions{}, control)
			testutil.Equal(t, "search", answer.code, ldap.ResultAuthorizationDenied)
			testutil.Equal(t, "entries", len(answer.dns), 0)
			bob.sendExtended(whoAmI, nil, control)
			testutil.Equal(t, "who am I", bob.receiveExtended().code, ldap.ResultAuthorizationDenied)
			checkEntries(t, srv, before)
		})
	}
}

// RFC 4370, 5: a rule for everybody does not make an anonymous client a user.
func TestAnonymousClientHasNoOtherIdentity(t *testing.T) {
	srv := newDirectoryServer(t, append(exampleRules(), proxyRule("*", "anonymous"), proxyRule("*", "*")))
	before := entriesOf(t, srv)
	anonymous := connect(t, srv)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	for _, dn := range []string{aliceDN, rootDN, ""} {
		code, _ := anonymous.changed(mail.tag, mail.op, actingAs(dn))
		testutil.Equal(t, "change as "+dn, code, ldap.ResultAuthorizationDenied)
	}
	checkEntries(t, srv, before)
}

// RFC 4370, 3: the control is critical, has a value and is there once. A client that
// forgets this must not get the rights of its own login.
func TestWrongProxyControls(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	before := entriesOf(t, srv)
	root := connectAs(t, srv, rootDN, rootPW)
	optional := actingAs(aliceDN)
	optional.Criticality = false
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	for name, controls := range map[string][]ldap.Control{
		"not critical": {optional},
		"twice":        {actingAs(aliceDN), actingAs(aliceDN)},
		"no value":     {{OID: proxyControl, Criticality: true}},
	} {
		code, _ := root.changed(mail.tag, mail.op, controls...)
		testutil.Equal(t, name, code, ldap.ResultProtocolError)
	}
	for _, oid := range []string{whoAmI, startTLS, cancelOID, "1.2.3.4"} {
		root.sendExtended(oid, nil, optional)
		testutil.Equal(t, "not critical on "+oid, root.receiveExtended().code, ldap.ResultProtocolError)
	}
	// Operations that change the login or the encryption do not take it.
	for _, oid := range []string{startTLS, cancelOID, "1.2.3.4"} {
		testutil.Equal(t, "critical on "+oid, root.extendedAs(aliceDN, oid, nil).code, ldap.ResultUnavailableCriticalExtension)
	}
	root.send(ldap.ApplicationBindRequest, testutil.Must((&ldap.BindRequest{
		Version: 3, Name: aliceDN, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(userSecret),
	}).Encode())(t), actingAs(aliceDN))
	testutil.Equal(t, "bind", resultCode(t, root.receive()), ldap.ResultUnavailableCriticalExtension)
	checkEntries(t, srv, before)
}

func TestPasswordChangeForAnotherUser(t *testing.T) {
	srv := newDirectoryServer(t, append(exampleRules(), proxyRule(aliceDN, bobDN)), withCertificate(t))
	bob := connectWithTLS(t, srv, bobDN, userSecret)
	before := entriesOf(t, srv)
	testutil.Equal(t, "password of bob as alice",
		bob.extendedAs(aliceDN, passwordModify, passwordRequest(bobDN, nil, newSecret)).code, ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "as anonymous",
		bob.extendedAs("", passwordModify, passwordRequest(aliceDN, nil, newSecret)).code, ldap.ResultUnwillingToPerform)
	checkEntries(t, srv, before)

	// A request without a user is for the user of the operation (RFC 3062, 2.1).
	testutil.Equal(t, "own password as alice",
		bob.extendedAs(aliceDN, passwordModify, passwordRequest(nil, userSecret, newSecret)).code, ldap.ResultSuccess)
	testutil.Equal(t, "new password of alice", connect(t, srv).bind(aliceDN, newSecret), ldap.ResultSuccess)
	testutil.Equal(t, "password of bob", connect(t, srv).bind(bobDN, userSecret), ldap.ResultSuccess)
}

// RFC 5805, 4.4: the control belongs to the start, and all updates have the rights
// of that user.
func TestTransactionForAnotherUser(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	bob := connectAs(t, srv, bobDN, userSecret)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	start := func() string {
		t.Helper()
		result := bob.extendedAs(aliceDN, startTransaction, nil)
		testutil.Equal(t, "start", result.code, ldap.ResultSuccess)
		return string(result.value)
	}

	before := entriesOf(t, srv)
	id := start()
	code, _ := bob.changed(mail.tag, mail.op, within(id), actingAs(aliceDN))
	testutil.Equal(t, "on an update", code, ldap.ResultProtocolError)
	bob.receiveAborted(id, ldap.ResultProtocolError)

	id = bob.begin()
	bob.store(id, mail)
	end := bertest.NewEncoder(64)
	pos := end.BeginSequence()
	end.WriteOctetString([]byte(id))
	end.EndSequence(pos)
	testutil.Equal(t, "on the end", bob.extendedAs(aliceDN, endTransaction, end.Bytes()).code, ldap.ResultProtocolError)
	checkEntries(t, srv, before)
	testutil.Equal(t, "with the own rights", bob.end(true, id).code, ldap.ResultInsufficientAccessRights)

	id = start()
	bob.store(id, mail)
	removeFirstRule(t, srv)
	testutil.Equal(t, "right taken before the end", bob.end(true, id).code, ldap.ResultAuthorizationDenied)
	checkEntries(t, srv, before)

	testutil.NoError(t, srv.aclManager.Change(acl.InsertRule(acl.NewACL(aliceDN, bobDN, acl.Proxy), 0)))
	id = start()
	bob.store(id, mail)
	bob.commit(id)
	entry := entriesOf(t, srv)[aliceDN].attributes
	testutil.Equal(t, "mail and author", fmt.Sprint(entry["mail"], entry["modifiersName"]), "[new@example.com] ["+aliceDN+"]")
}

// removeFirstRule takes the right of bob away.
func removeFirstRule(t *testing.T, srv *LDAPServer) {
	t.Helper()
	testutil.Equal(t, "first rule", srv.aclManager.GetRules()[0].Rights, acl.Proxy)
	testutil.NoError(t, srv.aclManager.Change(acl.RemoveRule(0)))
}

// The pages of one user must not go to another one.
func TestPagesBelongToTheUser(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	root := connectAs(t, srv, rootDN, rootPW)
	next := func(cookie []byte, controls ...ldap.Control) searchAnswer {
		return root.searchWith(searchOptions{}, append(controls, pageControl(2, cookie))...)
	}
	begin := func() []byte { return root.expectPage("first", root.page(searchOptions{}, 2, nil), 2, true) }

	for name, controls := range map[string][]ldap.Control{"alice": {actingAs(aliceDN)}, "anonymous": {actingAs("")}} {
		answer := next(begin(), controls...)
		testutil.Equal(t, "pages of root as "+name, answer.code, ldap.ResultUnwillingToPerform)
		testutil.Equal(t, "entries as "+name, len(answer.dns), 0)
	}
	testutil.Equal(t, "pages of root as root", len(next(begin(), actingAs(rootDN)).dns), 2)
}

// A persistent search has the rights of the user, and ends when the program may no
// longer work in the name of that user.
func TestPersistentSearchForAnotherUser(t *testing.T) {
	rules := append([]config.ACLRuleConfig{
		proxyRule(aliceDN, bobDN),
		{Target: bobDN, Subject: aliceDN, Rights: []string{"read", "search"}, Attributes: []string{"mail"}, Deny: true},
	}, exampleRules()...)
	srv := newDirectoryServer(t, rules)
	bob, root := connectAs(t, srv, bobDN, userSecret), connectAs(t, srv, rootDN, rootPW)
	bob.send(ldap.ApplicationSearchRequest, searchOptions{filter: present("mail")}.encode(), persistentSearch(), actingAs(aliceDN))
	testutil.Equal(t, "first result", bob.receiveChanges(1)[0].dn, aliceDN)
	waitFor(t, "the persistent search runs", func() bool { return srv.persistentSearchHandler.ActiveSessions() == 1 })

	testutil.Equal(t, "hidden change", root.replace(bobDN, "mail", "bob2@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "visible change", root.replace(aliceDN, "mail", "alice2@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "change", bob.receiveChanges(1)[0].dn, aliceDN)

	removeFirstRule(t, srv)
	testutil.Equal(t, "last change", root.replace(aliceDN, "mail", "alice3@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "end of the search", resultCode(t, bob.receive()), ldap.ResultAuthorizationDenied)
}

// The log must tell who worked in whose name.
func TestLogNamesBothUsers(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	var log strings.Builder
	srv.logger.SetLevel(logging.LevelInfo)
	srv.logger.SetOutput(&log)
	bob := connectAs(t, srv, bobDN, userSecret)
	testutil.Equal(t, "allowed", bob.extendedAs(aliceDN, whoAmI, nil).code, ldap.ResultSuccess)
	testutil.Equal(t, "refused", bob.extendedAs(rootDN, whoAmI, nil).code, ldap.ResultAuthorizationDenied)
	srv.logger.SetOutput(&strings.Builder{})

	for message, want := range map[string][]string{
		"work in the name of another user\"":         {"bob", aliceDN},
		"work in the name of another user refused\"": {"bob", "dn:" + rootDN},
	} {
		found := ""
		for line := range strings.Lines(log.String()) {
			if strings.Contains(line, message) {
				found = line
			}
		}
		for _, part := range want {
			if !strings.Contains(found, part) {
				t.Errorf("log line %q does not name %s", found, part)
			}
		}
	}
}
