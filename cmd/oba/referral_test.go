package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	manageDsaIT = "2.16.840.1.113730.3.4.2"

	exampleDN   = "dc=example,dc=com"
	partnerDN   = "ou=partner,dc=example,dc=com"
	partnerUser = "uid=erin," + partnerDN
	branchDN    = "ou=branch," + groupsDN
)

func manage() ldap.Control { return ldap.Control{OID: manageDsaIT, Criticality: true} }

func readURIs(t *testing.T, data []byte) string {
	t.Helper()
	var uris []string
	for d := ber.NewBERDecoder(data); d.Remaining() > 0; {
		uris = append(uris, string(testutil.Must(d.ReadOctetString())(t)))
	}
	return strings.Join(uris, " ")
}

// readReferral returns the result code and the URIs of a response.
func readReferral(t *testing.T, message *ldap.LDAPMessage) (ldap.ResultCode, string) {
	t.Helper()
	d := ber.NewBERDecoder(message.Operation.Data)
	code := ldap.ResultCode(testutil.Must(d.ReadEnumerated())(t))
	testutil.Must(d.ReadOctetString())(t)
	testutil.Must(d.ReadOctetString())(t)
	if !d.IsContextTag(3) {
		return code, ""
	}
	_, _, uris, err := d.ReadTaggedValue()
	testutil.NoError(t, err)
	return code, readURIs(t, uris)
}

// ask sends a request with controls and returns the result code and the URIs.
func (c *ldapClient) ask(tag int, op encodable, controls ...ldap.Control) (ldap.ResultCode, string) {
	c.t.Helper()
	c.send(tag, testutil.Must(op.Encode())(c.t), controls...)
	return readReferral(c.t, c.receive())
}

func addReferral(c *ldapClient, dn string, refs ...string) {
	c.t.Helper()
	code, reason := c.addWithReason(dn, map[string][]string{"objectClass": {"referral", "extensibleObject"}, "ref": refs})
	testutil.Equal(c.t, "add "+dn+" ("+reason+")", code, ldap.ResultSuccess)
}

// newReferralServer returns a server that holds ou=partner and ou=branch only as
// referrals, with an entry below ou=partner that nobody should see.
func newReferralServer(t *testing.T, rules []config.ACLRuleConfig, options ...func(*config.Config)) *LDAPServer {
	t.Helper()
	srv := newDirectoryServer(t, rules, options...)
	root := connectAs(t, srv, rootDN, rootPW)
	addReferral(root, partnerDN, "ldap://hostb.example.com/OU=People,O=Partner Partner site", "ldap://hostc.example.com:1389/")
	addReferral(root, branchDN, "ldaps://hostd.example.com/ou=caf%C3%A9%3F,o=d?cn?base?(cn=x)?!x-a=1")
	erin := &ldap.AddRequest{Entry: partnerUser, Attributes: []ldap.Attribute{
		{Type: "objectClass", Values: [][]byte{[]byte("device"), []byte("extensibleObject")}},
	}}
	for name, value := range map[string]string{"uid": "erin", "cn": "erin", "mail": "erin@example.com", "userPassword": userSecret} {
		erin.Attributes = append(erin.Attributes, ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}})
	}
	code, _ := root.ask(ldap.ApplicationAddRequest, erin, manage())
	testutil.Equal(t, "add below a referral with ManageDsaIT", code, ldap.ResultSuccess)
	return srv
}

func modifyMail(dn string) *ldap.ModifyRequest {
	return &ldap.ModifyRequest{Object: dn, Changes: []ldap.Modification{{
		Operation: ldap.ModifyOperationReplace,
		Attribute: ldap.Attribute{Type: "mail", Values: [][]byte{[]byte("new@example.com")}},
	}}}
}

// checkEntries compares all entries of the server with those of an earlier time.
func checkEntries(t *testing.T, srv *LDAPServer, before map[string]foundEntry) {
	t.Helper()
	if after := entriesOf(t, srv); !reflect.DeepEqual(after, before) {
		t.Errorf("entries = %v, want %v", after, before)
	}
}

// RFC 3296, 5.2 to 5.6: an operation on a referral entry, or below it, gives the
// URIs without their labels. The DN is that of the entry on the other server. The
// attributes, the scope and the filter are left out, and critical extensions stay.
func TestOperationsGiveReferrals(t *testing.T) {
	srv := newReferralServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)

	const (
		top    = "ldap://hostb.example.com/OU=People,O=Partner ldap://hostc.example.com:1389/ou=partner,dc=example,dc=com"
		below  = "ldap://hostb.example.com/uid=erin,OU=People,O=Partner ldap://hostc.example.com:1389/uid=erin,ou=partner,dc=example,dc=com"
		odd    = "ldap://hostb.example.com/cn=a%20b%3F,OU=People,O=Partner ldap://hostc.example.com:1389/cn=a%20b%3F,ou=partner,dc=example,dc=com"
		branch = "ldaps://hostd.example.com/ou=caf%C3%A9%3F,o=d????!x-a=1"
	)
	for name, tt := range map[string]struct {
		tag  int
		op   encodable
		uris string
	}{
		"compare":            {ldap.ApplicationCompareRequest, &ldap.CompareRequest{DN: partnerDN, Attribute: "ou", Value: []byte("partner")}, top},
		"compare below":      {ldap.ApplicationCompareRequest, &ldap.CompareRequest{DN: partnerUser, Attribute: "uid", Value: []byte("erin")}, below},
		"unknown attribute":  {ldap.ApplicationCompareRequest, &ldap.CompareRequest{DN: partnerUser, Attribute: "theirs", Value: []byte("x")}, below},
		"modify":             {ldap.ApplicationModifyRequest, modifyMail(partnerDN), top},
		"modify below":       {ldap.ApplicationModifyRequest, modifyMail(partnerUser), below},
		"modify a missing":   {ldap.ApplicationModifyRequest, modifyMail("cn=a b?," + partnerDN), odd},
		"extensions":         {ldap.ApplicationModifyRequest, modifyMail(branchDN), branch},
		"delete":             {ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerDN}, top},
		"delete below":       {ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerUser}, below},
		"add":                {ldap.ApplicationAddRequest, &ldap.AddRequest{Entry: partnerDN, Attributes: []ldap.Attribute{modifyMail("").Changes[0].Attribute}}, top},
		"rename":             {ldap.ApplicationModifyDNRequest, &ldap.ModifyDNRequest{Entry: partnerUser, NewRDN: "uid=x"}, below},
		"base":               {ldap.ApplicationSearchRequest, searchOptions{base: partnerDN}, strings.ReplaceAll(top+" ", " ", "??sub ")},
		"base, one level":    {ldap.ApplicationSearchRequest, searchOptions{base: partnerDN, oneLevel: true}, strings.ReplaceAll(top+" ", " ", "??one ")},
		"base below":         {ldap.ApplicationSearchRequest, searchOptions{base: partnerUser, baseOnly: true}, strings.ReplaceAll(below+" ", " ", "??base ")},
		"base with critical": {ldap.ApplicationSearchRequest, searchOptions{base: branchDN}, "ldaps://hostd.example.com/ou=caf%C3%A9%3F,o=d??sub??!x-a=1"},
	} {
		code, uris := root.ask(tt.tag, tt.op)
		testutil.Equal(t, name, code, ldap.ResultReferral)
		testutil.Equal(t, name+": URIs", uris, strings.TrimSpace(tt.uris))
	}
	checkEntries(t, srv, before)
}

// RFC 3296, 5.5: a search gives one reference for each referral entry in the
// scope, whether it matches the filter or not, and no entry from below it. RFC
// 4511, 4.5.3: the scope is sub for a subtree and base for one level.
func TestSearchGivesReferences(t *testing.T) {
	c := connectAs(t, newReferralServer(t, nil), rootDN, rootPW)
	partner := func(scope string) string {
		return "ldap://hostb.example.com/OU=People,O=Partner??" + scope +
			" ldap://hostc.example.com:1389/ou=partner,dc=example,dc=com??" + scope
	}
	const branch = "ldaps://hostd.example.com/ou=caf%C3%A9%3F,o=d??sub??!x-a=1"
	for name, tt := range map[string]struct {
		options    searchOptions
		dns        []string
		references []string
	}{
		"subtree":      {searchOptions{}, []string{exampleDN, usersDN, groupsDN, aliceDN, bobDN}, []string{partner("sub"), branch}},
		"with filter":  {searchOptions{equal: [2]string{"uid", "erin"}}, nil, []string{partner("sub"), branch}},
		"one level":    {searchOptions{oneLevel: true}, []string{usersDN, groupsDN}, []string{partner("base")}},
		"base":         {searchOptions{baseOnly: true}, []string{exampleDN}, nil},
		"other branch": {searchOptions{base: usersDN}, []string{usersDN, aliceDN, bobDN}, nil},
	} {
		answer := c.searchWith(tt.options)
		testutil.Equal(t, name, answer.code, ldap.ResultSuccess)
		for _, list := range [][]string{answer.dns, tt.dns, answer.references, tt.references} {
			slices.Sort(list)
		}
		if !slices.Equal(answer.dns, tt.dns) || !slices.Equal(answer.references, tt.references) {
			t.Errorf("%s: found %q and %q, want %q and %q", name, answer.dns, answer.references, tt.dns, tt.references)
		}
	}

	limited := c.searchWith(searchOptions{sizeLimit: 5})
	testutil.Equal(t, "references do not count for the size limit", limited.code, ldap.ResultSuccess)
	first := c.page(searchOptions{}, 3, nil)
	testutil.Equal(t, "references of the first page", len(first.references), 2)
	second := c.page(searchOptions{}, 3, c.expectPage("first page", first, 3, true))
	c.expectPage("second page", second, 2, false)
	testutil.Equal(t, "references of the second page", len(second.references), 0)
	only := c.page(searchOptions{equal: [2]string{"uid", "erin"}}, 3, nil)
	testutil.Equal(t, "references of an empty page", len(only.references), 2)
}

// RFC 4511, 4.5.3: an alias can lead to another server as well.
func TestAliasesLeadToReferrals(t *testing.T) {
	srv := newReferralServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	boss := "cn=boss," + usersDN
	addAlias(c, boss, partnerUser)
	addAlias(c, "cn=boss2,"+usersDN, partnerUser)

	const want = "ldap://hostb.example.com/uid=erin,OU=People,O=Partner??sub " +
		"ldap://hostc.example.com:1389/uid=erin,ou=partner,dc=example,dc=com??sub"
	code, uris := c.ask(ldap.ApplicationSearchRequest, searchOptions{base: boss, aliases: ldap.DerefAlways})
	testutil.Equal(t, "base", code, ldap.ResultReferral)
	testutil.Equal(t, "base: URIs", uris, want)

	answer := c.searchWith(searchOptions{base: usersDN, aliases: ldap.DerefAlways})
	testutil.Equal(t, "references", strings.Join(answer.references, "|"), want)
	answer = c.searchWith(searchOptions{aliases: ldap.DerefAlways})
	testutil.Equal(t, "references with the whole subtree", len(answer.references), 2)
}

// RFC 3296, 3: with ManageDsaIT a referral entry is a normal one. The control has
// no value.
func TestManageDsaIT(t *testing.T) {
	srv := newReferralServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)

	answer := c.searchWith(searchOptions{base: partnerDN}, manage())
	testutil.Equal(t, "search", answer.code, ldap.ResultSuccess)
	testutil.Equal(t, "entries", strings.Join(answer.dns, " "), partnerDN+" "+partnerUser)
	testutil.Equal(t, "references", len(answer.references), 0)

	code, _ := c.ask(ldap.ApplicationCompareRequest, &ldap.CompareRequest{DN: partnerDN, Attribute: "ou", Value: []byte("partner")}, manage())
	testutil.Equal(t, "compare", code, ldap.ResultCompareTrue)
	code, _ = c.ask(ldap.ApplicationModifyRequest, modifyMail(partnerUser), manage())
	testutil.Equal(t, "modify", code, ldap.ResultSuccess)
	testutil.Equal(t, "changed", mailOf(t, srv, partnerUser), "new@example.com")

	wrong := manage()
	wrong.Value = []byte("x")
	code, _ = c.ask(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerUser}, wrong)
	testutil.Equal(t, "control with a value", code, ldap.ResultProtocolError)
	testutil.Equal(t, "the entry stays", mailOf(t, srv, partnerUser), "new@example.com")

	code, _ = c.ask(ldap.ApplicationModifyDNRequest, &ldap.ModifyDNRequest{Entry: partnerUser, NewRDN: "uid=erin", NewSuperior: usersDN}, manage())
	testutil.Equal(t, "move", code, ldap.ResultSuccess)
	code, _ = c.ask(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerDN}, manage())
	testutil.Equal(t, "delete", code, ldap.ResultSuccess)
	testutil.Equal(t, "references are gone", len(c.searchWith(searchOptions{base: exampleDN, oneLevel: true}).references), 0)
}

// RFC 3296, 5.6.2: a move that involves another server gives affectsMultipleDSAs.
// 5.6.1: a bind never gives a referral.
func TestReferralsRefuseMovesAndLogins(t *testing.T) {
	srv := newReferralServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	for name, move := range map[string]*ldap.ModifyDNRequest{
		"new superior":         {Entry: bobDN, NewRDN: "uid=bob", NewSuperior: partnerDN},
		"below a new superior": {Entry: bobDN, NewRDN: "uid=bob", NewSuperior: "ou=x," + partnerDN},
		"new name":             {Entry: groupsDN, NewRDN: "ou=partner"},
		"referral in the tree": {Entry: groupsDN, NewRDN: "ou=teams", DeleteOldRDN: true},
	} {
		code, uris := root.ask(ldap.ApplicationModifyDNRequest, move)
		testutil.Equal(t, name, code, ldap.ResultAffectsMultipleDSAs)
		testutil.Equal(t, name+": URIs", uris, "")
	}
	for _, dn := range []string{partnerDN, partnerUser} {
		code, uris := connect(t, srv).ask(ldap.ApplicationBindRequest, &ldap.BindRequest{
			Version: 3, Name: dn, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(userSecret),
		})
		testutil.Equal(t, "bind as "+dn, code, ldap.ResultInvalidCredentials)
		testutil.Equal(t, "bind: URIs", uris, "")
	}
	checkEntries(t, srv, before)
}

// RFC 3296, 6: a referral tells where another server is, so only a user who may
// read it gets it. For any other one the subtree is missing.
func TestReferralsObeyAccessRules(t *testing.T) {
	read := []string{"read", "search", "compare", "delete"}
	srv := newReferralServer(t, []config.ACLRuleConfig{
		{Target: partnerDN, Subject: bobDN, Rights: read, Attributes: []string{"ou", "uid", "mail", "objectClass"}},
		{Target: groupsDN, Subject: bobDN, Rights: read},
		{Target: usersDN, Subject: aliceDN, Rights: read},
	})
	before := entriesOf(t, srv)
	alice, bob := connectAs(t, srv, aliceDN, userSecret), connectAs(t, srv, bobDN, userSecret)
	for name, tt := range map[string]struct {
		c    *ldapClient
		tag  int
		op   encodable
		want ldap.ResultCode
	}{
		"no right at all, base":   {alice, ldap.ApplicationSearchRequest, searchOptions{base: partnerDN}, ldap.ResultNoSuchObject},
		"no right at all, delete": {alice, ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerUser}, ldap.ResultInsufficientAccessRights},
		"ref is hidden, base":     {bob, ldap.ApplicationSearchRequest, searchOptions{base: partnerUser}, ldap.ResultNoSuchObject},
		"ref is hidden, delete":   {bob, ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerUser}, ldap.ResultNoSuchObject},
		"ref is hidden, compare": {bob, ldap.ApplicationCompareRequest,
			&ldap.CompareRequest{DN: partnerUser, Attribute: "uid", Value: []byte("erin")}, ldap.ResultNoSuchObject},
		"ref is readable": {bob, ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: branchDN}, ldap.ResultReferral},
	} {
		code, _ := tt.c.ask(tt.tag, tt.op)
		testutil.Equal(t, name, code, tt.want)
	}

	answer := bob.searchWith(searchOptions{})
	testutil.Equal(t, "references for bob", len(answer.references), 1)
	if slices.Contains(answer.dns, partnerDN) || slices.Contains(answer.dns, partnerUser) {
		t.Errorf("bob found %q", answer.dns)
	}
	checkEntries(t, srv, before)
}

// RFC 3296, 2.2: ref holds URIs. A client could not follow any other value.
func TestReferralValuesAreURIs(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	for _, ref := range []string{"hostb.example.com", "ldap:hostb", "ldap://hostb/ou=%zz", "ldap://user@hostb/", "ldap://hostb/o=a#b"} {
		code, _ := root.addWithReason(partnerDN, map[string][]string{"objectClass": {"referral", "extensibleObject"}, "ref": {ref}})
		testutil.Equal(t, ref, code, ldap.ResultInvalidAttributeSyntax)
	}
	testutil.Equal(t, "entries", len(entriesOf(t, srv)), 5)
	addReferral(root, partnerDN, "https://example.com/people?a=b", "ldap:///o=b")
	code, uris := root.ask(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerDN})
	testutil.Equal(t, "delete", code, ldap.ResultReferral)
	testutil.Equal(t, "URIs", uris, "https://example.com/people?a=b ldap:///o=b")
}

// A persistent search gives the references with its first results and no changes of
// the entries that another server holds.
func TestPersistentSearchGivesReferences(t *testing.T) {
	srv := newReferralServer(t, nil)
	c, root := connectAs(t, srv, rootDN, rootPW), connectAs(t, srv, rootDN, rootPW)
	c.send(ldap.ApplicationSearchRequest, searchOptions{filter: present("uid")}.encode(), persistentSearch())
	c.receiveChanges(2) // alice and bob
	for range 2 {
		testutil.Equal(t, "reference", c.receive().Operation.Tag, ldap.ApplicationSearchResultReference)
	}
	code, _ := root.ask(ldap.ApplicationModifyRequest, modifyMail(partnerUser), manage())
	testutil.Equal(t, "change below the referral", code, ldap.ResultSuccess)
	testutil.Equal(t, "other change", root.replace(bobDN, "mail", "new@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "next change", c.receiveChanges(1)[0].dn, bobDN)

	base := connectAs(t, srv, rootDN, rootPW)
	base.send(ldap.ApplicationSearchRequest, searchOptions{base: partnerDN, baseOnly: true}.encode(), persistentSearch())
	code, uris := readReferral(t, base.receive())
	testutil.Equal(t, "base", code, ldap.ResultReferral)
	testutil.Equal(t, "base: URIs", uris, "ldap://hostb.example.com/OU=People,O=Partner??base "+
		"ldap://hostc.example.com:1389/ou=partner,dc=example,dc=com??base")
}

// RFC 3062, 2 and RFC 4511, 4.12: an extended response can hold a referral.
func TestPasswordChangeGivesReferral(t *testing.T) {
	srv := newReferralServer(t, nil, withCertificate(t))
	root := connectWithTLS(t, srv, rootDN, rootPW)
	for name, old := range map[string]any{"new password": nil, "old and new password": userSecret} {
		root.sendExtended(passwordModify, passwordRequest(partnerUser, old, newSecret))
		code, uris := readReferral(t, root.receive())
		testutil.Equal(t, name, code, ldap.ResultReferral)
		testutil.Equal(t, name+": URIs", uris, "ldap://hostb.example.com/uid=erin,OU=People,O=Partner "+
			"ldap://hostc.example.com:1389/uid=erin,ou=partner,dc=example,dc=com")
	}
}

// Each server of a cluster gives the same referral, and ManageDsaIT works on each.
func TestReferralsInACluster(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	addReferral(c.root(c.leader()), partnerDN, "ldap://hostb.example.com/o=b")
	c.checkEqual()
	for id := range c.servers {
		root := c.root(id)
		code, uris := root.ask(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: partnerUser})
		testutil.Equal(t, "delete", code, ldap.ResultReferral)
		testutil.Equal(t, "URIs", uris, "ldap://hostb.example.com/uid=erin,o=b")
		code, _ = root.ask(ldap.ApplicationModifyDNRequest, &ldap.ModifyDNRequest{Entry: groupsDN, NewRDN: "ou=groups", NewSuperior: partnerDN})
		testutil.Equal(t, "move", code, ldap.ResultAffectsMultipleDSAs)
		code, _ = root.ask(ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: partnerDN, Changes: []ldap.Modification{{
			Operation: ldap.ModifyOperationReplace,
			Attribute: ldap.Attribute{Type: "description", Values: [][]byte{[]byte("x")}},
		}}}, manage())
		testutil.Equal(t, "modify with ManageDsaIT", code, ldap.ResultSuccess)
	}
}
