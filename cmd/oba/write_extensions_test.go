package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

const (
	assertionOID = "1.3.6.1.1.12"
	preReadOID   = "1.3.6.1.1.13.1"
	postReadOID  = "1.3.6.1.1.13.2"
)

func equals(attribute, value string) []byte {
	e := bertest.NewEncoder(64)
	e.WriteOctetString([]byte(attribute))
	e.WriteOctetString([]byte(value))
	return composed(ldap.FilterTagEquality, e.Bytes())
}

func asserting(filter []byte) ldap.Control {
	return ldap.Control{OID: assertionOID, Criticality: true, Value: filter}
}

// reading asks for a copy of the entry with the attributes.
func reading(oid string, attributes ...string) ldap.Control {
	e := bertest.NewEncoder(64)
	pos := e.BeginSequence()
	for _, name := range attributes {
		e.WriteOctetString([]byte(name))
	}
	e.EndSequence(pos)
	return ldap.Control{OID: oid, Criticality: true, Value: e.Bytes()}
}

// changed sends a request and returns the result code and the copies of the entry.
func (c *ldapClient) changed(tag int, op encodable, controls ...ldap.Control) (ldap.ResultCode, map[string]foundEntry) {
	c.t.Helper()
	c.send(tag, testutil.Must(op.Encode())(c.t), controls...)
	answer := c.receive()
	copies := map[string]foundEntry{}
	for _, control := range answer.Controls {
		copies[control.OID] = parseCopy(c.t, control.Value)
	}
	return resultCode(c.t, answer), copies
}

// parseCopy reads the value of a response control, which is a SearchResultEntry
// (RFC 4527, 3.1).
func parseCopy(t *testing.T, value []byte) foundEntry {
	t.Helper()
	contents := testutil.Must(ber.NewBERDecoder(value).ReadApplicationTagContents(ldap.ApplicationSearchResultEntry))(t)
	var data []byte
	for contents.Remaining() > 0 {
		data = append(data, testutil.Must(contents.ReadRawValue())(t)...)
	}
	return parseEntry(t, &ldap.LDAPMessage{Operation: &ldap.RawOperation{Tag: ldap.ApplicationSearchResultEntry, Data: data}})
}

func checkCopy(t *testing.T, what string, entry foundEntry, dn, attributes string) {
	t.Helper()
	var shown []string
	for _, name := range entry.names() {
		shown = append(shown, name+"="+strings.Join(entry.attributes[name], "|"))
	}
	testutil.Equal(t, what+": DN", entry.dn, dn)
	testutil.Equal(t, what+": attributes", strings.Join(shown, " "), attributes)
}

func addCarol() *ldap.AddRequest {
	carol := &ldap.AddRequest{Entry: carolDN}
	for name, value := range userAttributes("carol") {
		carol.Attributes = append(carol.Attributes, ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}})
	}
	return carol
}

// RFC 4528, 3: the operation runs only when the assertion is true. It is about the
// entry of the request, the base of a search and the new entry of an add.
func TestAssertionDecidesOnEachOperation(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	rename := &ldap.ModifyDNRequest{Entry: aliceDN, NewRDN: "uid=alicia", DeleteOldRDN: true}
	compare := &ldap.CompareRequest{DN: aliceDN, Attribute: "sn", Value: []byte("Smith")}
	operations := []struct {
		name   string
		tag    int
		op     encodable
		holds  []byte
		result ldap.ResultCode
	}{
		{"compare", ldap.ApplicationCompareRequest, compare, equals("uid", "ALICE"), ldap.ResultCompareTrue},
		{"search", ldap.ApplicationSearchRequest, searchOptions{base: aliceDN, equal: [2]string{"cn", "nobody"}}, equals("uid", "alice"), ldap.ResultSuccess},
		{"add", ldap.ApplicationAddRequest, addCarol(), equals("mail", "carol@example.com"), ldap.ResultSuccess},
		{"modify", ldap.ApplicationModifyRequest, modifyMail(aliceDN), equals("mail", "alice@example.com"), ldap.ResultSuccess},
		{"rename", ldap.ApplicationModifyDNRequest, rename, equals("uid", "alice"), ldap.ResultSuccess},
		{"delete", ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: bobDN}, composed(ldap.FilterTagAnd), ldap.ResultSuccess},
	}
	for _, tt := range operations {
		for name, filter := range map[string][]byte{
			"false":     equals("uid", "somebody"),
			"undefined": composed(ldap.FilterTagNot, equals("theirAttribute", "x")),
			"password":  present("userPassword"),
		} {
			code, copies := c.changed(tt.tag, tt.op, asserting(filter))
			testutil.Equal(t, tt.name+" with a "+name+" assertion", code, ldap.ResultAssertionFailed)
			testutil.Equal(t, tt.name+": copies", len(copies), 0)
		}
	}
	checkEntries(t, srv, before)
	for _, tt := range operations {
		code, _ := c.changed(tt.tag, tt.op, asserting(tt.holds))
		testutil.Equal(t, tt.name+" with a true assertion", code, tt.result)
	}
	after := entriesOf(t, srv)
	testutil.Equal(t, "carol exists", after[carolDN].dn, carolDN)
	testutil.Equal(t, "bob exists", after[bobDN].dn, "")
	testutil.Equal(t, "mail of the renamed entry", strings.Join(after["uid=alicia,"+usersDN].attributes["mail"], " "), "new@example.com")
}

// docs/ldap-design.md, Changes with Conditions and Copies: a missing entry gives
// noSuchObject, and the base of a search is checked before the search.
func TestAssertionOnMissingEntriesAndBases(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	holds := asserting(composed(ldap.FilterTagAnd))
	for name, tt := range map[string]struct {
		tag int
		op  encodable
	}{
		"compare": {ldap.ApplicationCompareRequest, &ldap.CompareRequest{DN: carolDN, Attribute: "sn", Value: []byte("x")}},
		"modify":  {ldap.ApplicationModifyRequest, modifyMail(carolDN)},
		"delete":  {ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: carolDN}},
		"rename":  {ldap.ApplicationModifyDNRequest, &ldap.ModifyDNRequest{Entry: carolDN, NewRDN: "uid=x"}},
		"search":  {ldap.ApplicationSearchRequest, searchOptions{base: carolDN}},
	} {
		code, _ := c.changed(tt.tag, tt.op, holds)
		testutil.Equal(t, name, code, ldap.ResultNoSuchObject)
	}

	answer := c.searchWith(searchOptions{equal: [2]string{"uid", "bob"}}, asserting(equals("uid", "bob")))
	testutil.Equal(t, "assertion that holds only for a result", answer.code, ldap.ResultAssertionFailed)
	testutil.Equal(t, "results", len(answer.dns), 0)
	answer = c.searchWith(searchOptions{equal: [2]string{"uid", "bob"}}, asserting(equals("dc", "example")))
	testutil.Equal(t, "assertion on the base", answer.code, ldap.ResultSuccess)
	testutil.Equal(t, "results", strings.Join(answer.dns, " "), bobDN)
	for class, want := range map[string]ldap.ResultCode{"top": ldap.ResultSuccess, "person": ldap.ResultAssertionFailed} {
		answer = c.searchWith(searchOptions{rootDSE: true}, asserting(equals("objectClass", class)))
		testutil.Equal(t, "assertion on the root DSE", answer.code, want)
	}
}

// RFC 4527, 3.1 and 3.2: the copies come from before and after the change, with
// the attributes that a search with the same list returns.
func TestCopiesOfChangedEntries(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	names := []string{"MAIL", "uid", "userPassword"}
	before, after := reading(preReadOID, names...), reading(postReadOID, names...)

	code, copies := c.changed(ldap.ApplicationAddRequest, addCarol(), after)
	testutil.Equal(t, "add", code, ldap.ResultSuccess)
	checkCopy(t, "after the add", copies[postReadOID], carolDN, "mail=carol@example.com uid=carol")

	code, copies = c.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), before, after)
	testutil.Equal(t, "modify", code, ldap.ResultSuccess)
	checkCopy(t, "before the modify", copies[preReadOID], aliceDN, "mail=alice@example.com uid=alice")
	checkCopy(t, "after the modify", copies[postReadOID], aliceDN, "mail=new@example.com uid=alice")

	code, copies = c.changed(ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: aliceDN}, before, after)
	testutil.Equal(t, "modify without changes", code, ldap.ResultSuccess)
	checkCopy(t, "before no change", copies[preReadOID], aliceDN, "mail=new@example.com uid=alice")
	checkCopy(t, "after no change", copies[postReadOID], aliceDN, "mail=new@example.com uid=alice")

	rename := &ldap.ModifyDNRequest{Entry: strings.ToUpper(aliceDN), NewRDN: "uid=Alicia", DeleteOldRDN: true}
	code, copies = c.changed(ldap.ApplicationModifyDNRequest, rename, before, after)
	testutil.Equal(t, "rename", code, ldap.ResultSuccess)
	checkCopy(t, "before the rename", copies[preReadOID], aliceDN, "mail=new@example.com uid=alice")
	checkCopy(t, "after the rename", copies[postReadOID], "uid=Alicia,"+usersDN, "mail=new@example.com uid=Alicia")

	code, copies = c.changed(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: bobDN}, before)
	testutil.Equal(t, "delete", code, ldap.ResultSuccess)
	checkCopy(t, "before the delete", copies[preReadOID], bobDN, "mail=bob@example.com uid=bob")

	code, copies = c.changed(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: bobDN}, before)
	testutil.Equal(t, "delete again", code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "copies of a failed change", len(copies), 0)
}

// An empty list asks for all user attributes (RFC 4511, 4.5.1.8). The new values of
// the operational attributes are in the copy.
func TestCopiesFollowTheAttributeList(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	_, copies := c.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), reading(postReadOID))
	testutil.Equal(t, "all user attributes", strings.Join(copies[postReadOID].names(), " "), "cn mail objectClass sn uid")
	_, copies = c.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), reading(postReadOID, "1.1"))
	checkCopy(t, "no attributes", copies[postReadOID], aliceDN, "")
	_, copies = c.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), reading(postReadOID, "modifiersName", "entryDN"))
	testutil.Equal(t, "modifier", strings.Join(copies[postReadOID].attributes["modifiersName"], " "), rootDN)
}

// RFC 4527, 4 and RFC 4528, 5: neither control may tell what the user cannot read
// or search.
func TestExtensionsObeyAccessRules(t *testing.T) {
	writer := config.ACLRuleConfig{Target: usersDN, Subject: bobDN, Rights: []string{"write"}}
	srv := newDirectoryServer(t, []config.ACLRuleConfig{
		writer,
		{Target: usersDN, Subject: "self", Rights: []string{"read", "write", "search", "compare"}, Attributes: []string{"objectClass", "uid", "mail"}},
	})
	alice := connectAs(t, srv, aliceDN, userSecret)
	code, copies := alice.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), reading(preReadOID, "mail", "sn"), reading(postReadOID))
	testutil.Equal(t, "change of the own entry", code, ldap.ResultSuccess)
	checkCopy(t, "readable attributes", copies[preReadOID], aliceDN, "mail=alice@example.com")
	testutil.Equal(t, "attributes after", strings.Join(copies[postReadOID].names(), " "), "mail objectClass uid")

	before := entriesOf(t, srv)
	compare := &ldap.CompareRequest{DN: aliceDN, Attribute: "uid", Value: []byte("alice")}
	for _, surname := range []string{"Smith", "Jones"} { // The answers must not differ.
		code, _ = alice.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), asserting(equals("sn", surname)))
		testutil.Equal(t, "assertion on a hidden attribute", code, ldap.ResultAssertionFailed)
		code, _ = alice.changed(ldap.ApplicationCompareRequest, compare, asserting(composed(ldap.FilterTagNot, equals("sn", surname))))
		testutil.Equal(t, "negated assertion on a hidden attribute", code, ldap.ResultCompareTrue)
	}
	bob := connectAs(t, srv, bobDN, userSecret)
	code, _ = bob.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), asserting(composed(ldap.FilterTagAnd)))
	testutil.Equal(t, "assertion on an entry that the user may not find", code, ldap.ResultAssertionFailed)
	code, copies = alice.changed(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: bobDN}, reading(preReadOID), asserting(equals("uid", "bob")))
	testutil.Equal(t, "delete without the right", code, ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "copies of a refused change", len(copies), 0)
	checkEntries(t, srv, before)

	code, copies = bob.changed(ldap.ApplicationModifyRequest, modifyMail(aliceDN), reading(preReadOID), reading(postReadOID))
	testutil.Equal(t, "change without the right to read", code, ldap.ResultSuccess)
	checkCopy(t, "hidden entry before", copies[preReadOID], aliceDN, "")
	checkCopy(t, "hidden entry after", copies[postReadOID], aliceDN, "")
}

// RFC 4511, 4.1.11, RFC 4527, 3 and RFC 4528, 3: a wrong value is a protocol
// error, and a critical control on another operation stops it.
func TestWrongExtensionControls(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	modify, remove := modifyMail(aliceDN), &ldap.DeleteRequest{DN: bobDN}
	filter := equals("uid", "alice")
	for name, tt := range map[string]struct {
		tag     int
		op      encodable
		control ldap.Control
		want    ldap.ResultCode
	}{
		"assertion without a value":  {ldap.ApplicationModifyRequest, modify, asserting(nil), ldap.ResultProtocolError},
		"assertion with a cut value": {ldap.ApplicationModifyRequest, modify, asserting(filter[:len(filter)-1]), ldap.ResultProtocolError},
		"assertion with two filters": {ldap.ApplicationModifyRequest, modify, asserting(slices.Concat(filter, filter)), ldap.ResultProtocolError},
		"pre-read without a value":   {ldap.ApplicationModifyRequest, modify, ldap.Control{OID: preReadOID, Criticality: true}, ldap.ResultProtocolError},
		"post-read of a filter":      {ldap.ApplicationModifyRequest, modify, ldap.Control{OID: postReadOID, Value: filter}, ldap.ResultProtocolError},
		"pre-read of an add":         {ldap.ApplicationAddRequest, addCarol(), reading(preReadOID), ldap.ResultUnavailableCriticalExtension},
		"post-read of a delete":      {ldap.ApplicationDelRequest, remove, reading(postReadOID), ldap.ResultUnavailableCriticalExtension},
	} {
		code, copies := c.changed(tt.tag, tt.op, tt.control)
		testutil.Equal(t, name, code, tt.want)
		testutil.Equal(t, name+": copies", len(copies), 0)
	}
	// RFC 4525, 2: an increment has exactly one value.
	for _, values := range [][][]byte{{}, {[]byte("1"), []byte("2")}} {
		increment := &ldap.ModifyRequest{Object: aliceDN, Changes: []ldap.Modification{{
			Operation: ldap.ModifyOperationIncrement, Attribute: ldap.Attribute{Type: "uidNumber", Values: values},
		}}}
		testutil.Equal(t, fmt.Sprintf("increment with %d values", len(values)), c.request(ldap.ApplicationModifyRequest, increment), ldap.ResultProtocolError)
	}
	checkEntries(t, srv, before)

	optional := reading(postReadOID)
	optional.Criticality = false
	code, copies := c.changed(ldap.ApplicationDelRequest, remove, optional)
	testutil.Equal(t, "delete with an unsuitable control that is not critical", code, ldap.ResultSuccess)
	testutil.Equal(t, "copies", len(copies), 0)
}

// RFC 4529, 2: "@" and a class name ask for all attributes of the class and its
// superiors. An unknown class is ignored.
func TestSearchForTheAttributesOfAClass(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	for list, want := range map[string]string{
		"@person":            "cn objectClass sn",
		"@PERSON mail":       "cn mail objectClass sn",
		"@2.5.6.6":           "cn objectClass sn",
		"@inetOrgPerson":     "cn mail objectClass sn uid",
		"@theirClass":        "",
		"@person;lang-tr":    "",
		"@theirClass mail":   "mail",
		"@dcObject @account": "objectClass uid",
	} {
		entries, code := c.search(searchOptions{equal: [2]string{"uid", "alice"}, attributes: strings.Fields(list)})
		testutil.Equal(t, list, code, ldap.ResultSuccess)
		testutil.Equal(t, list+": attributes", strings.Join(entries[aliceDN].names(), " "), want)
	}
}

// docs/cluster-design.md, promise 3: the leader makes the change and the copies,
// and the client of each server gets them.
func TestExtensionsWorkOnEveryServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	linux := userAttributes("alice")
	testutil.Equal(t, "add", c.root(c.leader()).add(aliceDN, linux), ldap.ResultSuccess)
	c.checkEqual()
	posix := &ldap.ModifyRequest{Object: aliceDN}
	for name, value := range map[string]string{"objectClass": "posixAccount", "uidNumber": "1000", "gidNumber": "100", "homeDirectory": "/home/alice"} {
		posix.Changes = append(posix.Changes, ldap.Modification{
			Operation: ldap.ModifyOperationAdd, Attribute: ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}},
		})
	}
	testutil.Equal(t, "make it a Linux account", c.root(1).request(ldap.ApplicationModifyRequest, posix), ldap.ResultSuccess)
	increment := &ldap.ModifyRequest{Object: aliceDN, Changes: []ldap.Modification{{
		Operation: ldap.ModifyOperationIncrement, Attribute: ldap.Attribute{Type: "uidNumber", Values: [][]byte{[]byte("1")}},
	}}}
	for id := uint64(1); id <= 3; id++ {
		old, next := fmt.Sprint(999+id), fmt.Sprint(1000+id)
		root := c.root(id)
		code, _ := root.changed(ldap.ApplicationModifyRequest, increment, asserting(equals("uidNumber", "7")))
		testutil.Equal(t, "false assertion", code, ldap.ResultAssertionFailed)
		code, copies := root.changed(ldap.ApplicationModifyRequest, increment,
			asserting(equals("uidNumber", old)), reading(preReadOID, "uidNumber"), reading(postReadOID, "uidNumber"))
		testutil.Equal(t, "increment", code, ldap.ResultSuccess)
		checkCopy(t, "before", copies[preReadOID], aliceDN, "uidNumber="+old)
		checkCopy(t, "after", copies[postReadOID], aliceDN, "uidNumber="+next)
	}
	c.checkEqual()
}
