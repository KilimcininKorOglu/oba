package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// Tests of RFC 5805. The rules that the RFC leaves open are in docs/ldap-design.md,
// "Transactions".

const (
	startTransaction   = "1.3.6.1.1.21.1"
	transactionControl = "1.3.6.1.1.21.2"
	endTransaction     = "1.3.6.1.1.21.3"
	abortedTransaction = "1.3.6.1.1.21.4"
)

// begin starts a transaction and returns its identifier.
func (c *ldapClient) begin() string {
	c.t.Helper()
	result := c.extended(startTransaction, nil)
	testutil.Equal(c.t, "start", result.code, ldap.ResultSuccess)
	testutil.Equal(c.t, "response name", result.name, "")
	testutil.Equal(c.t, "identifier is there", len(result.value) > 0, true)
	return string(result.value)
}

func within(id string) ldap.Control {
	return ldap.Control{OID: transactionControl, Criticality: true, Value: []byte(id)}
}

// step is an update of a transaction.
type step struct {
	tag      int
	op       encodable
	controls []ldap.Control
}

func addStep(dn string, attributes map[string]string) step {
	request := &ldap.AddRequest{Entry: dn}
	for name, value := range attributes {
		request.Attributes = append(request.Attributes, ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}})
	}
	return step{tag: ldap.ApplicationAddRequest, op: request}
}

func deleteStep(dn string) step {
	return step{tag: ldap.ApplicationDelRequest, op: &ldap.DeleteRequest{DN: dn}}
}

func replaceStep(dn, attribute, value string, controls ...ldap.Control) step {
	return step{ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: dn, Changes: []ldap.Modification{{
		Operation: ldap.ModifyOperationReplace,
		Attribute: ldap.Attribute{Type: attribute, Values: [][]byte{[]byte(value)}},
	}}}, controls}
}

func renameStep(dn, rdn string) step {
	return step{tag: ldap.ApplicationModifyDNRequest, op: &ldap.ModifyDNRequest{Entry: dn, NewRDN: rdn, DeleteOldRDN: true}}
}

// store sends the updates for the transaction and returns their message IDs.
func (c *ldapClient) store(id string, steps ...step) (ids []int) {
	c.t.Helper()
	for i, s := range steps {
		code, copies := c.changed(s.tag, s.op, append([]ldap.Control{within(id)}, s.controls...)...)
		testutil.Equal(c.t, fmt.Sprintf("answer to update %d", i), code, ldap.ResultSuccess)
		testutil.Equal(c.t, "copies before the end", len(copies), 0)
		ids = append(ids, c.nextID)
	}
	return ids
}

// settled is the response to the end of a transaction.
type settled struct {
	code   ldap.ResultCode
	failed int                           // Message ID, or 0
	copies map[int]map[string]foundEntry // By message ID and control
	value  []byte
}

func (c *ldapClient) end(commit bool, id string) settled {
	c.t.Helper()
	e := bertest.NewEncoder(64)
	pos := e.BeginSequence()
	if !commit { // TRUE is the default.
		e.WriteBoolean(false)
	}
	e.WriteOctetString([]byte(id))
	e.EndSequence(pos)
	answer := c.extended(endTransaction, e.Bytes())
	testutil.Equal(c.t, "response name", answer.name, "")
	return parseSettled(c.t, answer)
}

func parseSettled(t *testing.T, answer extendedResult) settled {
	t.Helper()
	result := settled{code: answer.code, value: answer.value, copies: map[int]map[string]foundEntry{}}
	if answer.value == nil {
		return result
	}
	value := testutil.Must(ber.NewBERDecoder(answer.value).ReadSequenceContents())(t)
	_, _, tag, err := value.PeekTag()
	testutil.NoError(t, err)
	if tag == ber.TagInteger {
		result.failed = int(testutil.Must(value.ReadInteger())(t))
	}
	if value.Remaining() == 0 {
		return result
	}
	updates := testutil.Must(value.ReadSequenceContents())(t)
	for updates.Remaining() > 0 {
		update := testutil.Must(updates.ReadSequenceContents())(t)
		id := int(testutil.Must(update.ReadInteger())(t))
		result.copies[id] = map[string]foundEntry{}
		controls := testutil.Must(update.ReadSequenceContents())(t)
		for controls.Remaining() > 0 {
			control := testutil.Must(controls.ReadSequenceContents())(t)
			oid := string(testutil.Must(control.ReadOctetString())(t))
			result.copies[id][oid] = parseCopy(t, testutil.Must(control.ReadOctetString())(t))
		}
	}
	testutil.Equal(t, "bytes after the updates", value.Remaining(), 0)
	return result
}

// commit ends a transaction that must succeed without a value.
func (c *ldapClient) commit(id string) {
	c.t.Helper()
	result := c.end(true, id)
	testutil.Equal(c.t, "commit", result.code, ldap.ResultSuccess)
	if result.value != nil {
		c.t.Errorf("value = %x, want none", result.value)
	}
}

func valuesOf(entries map[string]foundEntry, dn, attribute string) string {
	return strings.Join(entries[dn].attributes[attribute], "|")
}

// RFC 5805, 3.4: the server makes each update in turn, so it depends on those
// before it. Nothing is visible before the end.
func TestTransactionMakesItsUpdatesInOrder(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	const team, dave, alicia = "OU=Team," + usersDN, "uid=dave,OU=Team," + usersDN, "uid=alicia," + usersDN
	newBob := userAttributes("bob")
	newBob["mail"] = "second@example.com"

	id := c.begin()
	c.store(id,
		addStep(team, map[string]string{"objectClass": "organizationalUnit", "ou": "Team"}),
		addStep("uid=dave,ou=team,"+usersDN, userAttributes("dave")),
		deleteStep(bobDN), addStep(bobDN, newBob),
		renameStep(aliceDN, "uid=alicia"), replaceStep(alicia, "mail", "alicia@example.com"),
		addStep(aliceDN, userAttributes("alice")), // The uid is free again.
	)
	checkEntries(t, srv, before)
	c.commit(id)

	after := entriesOf(t, srv)
	testutil.Equal(t, "entries", len(after), len(before)+3)
	testutil.Equal(t, "child of the new entry", valuesOf(after, dave, "uid"), "dave")
	testutil.Equal(t, "entry that was deleted and added", valuesOf(after, bobDN, "mail"), "second@example.com")
	testutil.Equal(t, "renamed entry", valuesOf(after, alicia, "mail"), "alicia@example.com")
	testutil.Equal(t, "new owner of the uid", valuesOf(after, aliceDN, "mail"), "alice@example.com")
	testutil.Equal(t, "password of the new user", connect(t, srv).bind(dave, userSecret), ldap.ResultSuccess)

	id = c.begin()
	c.store(id, deleteStep(dave), deleteStep(team))
	c.commit(id)
	testutil.Equal(t, "entries without the team", len(entriesOf(t, srv)), len(before)+1)
}

// RFC 5805, 2.3 and 3.4: all updates take effect or none, and the response names
// the one that failed.
func TestFailedUpdateUndoesTheTransaction(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	large := strings.Repeat("x", 40)
	for name, tt := range map[string]struct {
		steps  []step
		failed int
		want   ldap.ResultCode
	}{
		"missing entry":         {[]step{mail, deleteStep(carolDN), mail}, 1, ldap.ResultNoSuchObject},
		"first update":          {[]step{deleteStep(carolDN), mail}, 0, ldap.ResultNoSuchObject},
		"last update":           {[]step{mail, addStep(carolDN, userAttributes("carol")), addStep(carolDN, userAttributes("carol"))}, 2, ldap.ResultEntryAlreadyExists},
		"entry with children":   {[]step{mail, deleteStep(usersDN)}, 1, ldap.ResultNotAllowedOnNonLeaf},
		"deleted entry":         {[]step{deleteStep(bobDN), replaceStep(bobDN, "mail", large)}, 1, ldap.ResultNoSuchObject},
		"old name":              {[]step{renameStep(aliceDN, "uid=alicia"), mail}, 1, ldap.ResultNoSuchObject},
		"schema":                {[]step{mail, replaceStep(bobDN, "homeDirectory", "/home/bob")}, 1, ldap.ResultObjectClassViolation},
		"DN syntax":             {[]step{mail, deleteStep("bob")}, 1, ldap.ResultInvalidDNSyntax},
		"assertion on old data": {[]step{mail, replaceStep(aliceDN, "mail", large, asserting(equals("mail", "alice@example.com")))}, 1, ldap.ResultAssertionFailed},
	} {
		t.Run(name, func(t *testing.T) {
			c.t = t
			id := c.begin()
			ids := c.store(id, tt.steps...)
			result := c.end(true, id)
			testutil.Equal(t, "result", result.code, tt.want)
			testutil.Equal(t, "failed update", result.failed, ids[tt.failed])
			testutil.Equal(t, "copies", len(result.copies), 0)
			checkEntries(t, srv, before)
			testutil.Equal(t, "second end", c.end(true, id).code, ldap.ResultUnwillingToPerform)
		})
	}
	c.t = t
	// The same updates work when nothing fails.
	id := c.begin()
	c.store(id, mail, replaceStep(aliceDN, "mail", "last@example.com", asserting(equals("mail", "new@example.com"))))
	c.commit(id)
	testutil.Equal(t, "mail", mailOf(t, srv, aliceDN), "last@example.com")
}

// RFC 5805, 4.5: the copies come with the response to the end.
func TestCopiesComeWithTheEndOfATransaction(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	before, after := reading(preReadOID, "mail"), reading(postReadOID, "mail")
	id := c.begin()
	ids := c.store(id,
		replaceStep(aliceDN, "mail", "1@example.com", before, after),
		replaceStep(bobDN, "mail", "x@example.com"),
		replaceStep(aliceDN, "mail", "2@example.com", before),
	)
	result := c.end(true, id)
	testutil.Equal(t, "commit", result.code, ldap.ResultSuccess)
	testutil.Equal(t, "failed update", result.failed, 0)
	testutil.Equal(t, "updates with copies", len(result.copies), 2)
	checkCopy(t, "before the first", result.copies[ids[0]][preReadOID], aliceDN, "mail=alice@example.com")
	checkCopy(t, "after the first", result.copies[ids[0]][postReadOID], aliceDN, "mail=1@example.com")
	checkCopy(t, "before the last", result.copies[ids[2]][preReadOID], aliceDN, "mail=1@example.com")
}

// An identifier is good for one connection, one login and one end.
func TestTransactionIdentifiers(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	before := entriesOf(t, srv)
	c, other := connectAs(t, srv, rootDN, rootPW), connectAs(t, srv, rootDN, rootPW)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	refused := func(what string, c *ldapClient, id string) {
		t.Helper()
		code, _ := c.changed(mail.tag, mail.op, within(id))
		testutil.Equal(t, what+": update", code, ldap.ResultUnwillingToPerform)
		testutil.Equal(t, what+": end", c.end(true, id).code, ldap.ResultUnwillingToPerform)
	}

	testutil.Equal(t, "start with a value", c.extended(startTransaction, []byte{}).code, ldap.ResultProtocolError)
	refused("empty identifier", c, "")
	id := c.begin()
	testutil.Equal(t, "second start", c.extended(startTransaction, nil).code, ldap.ResultBusy)
	c.store(id, mail)
	refused("identifier of another connection", other, id)
	refused("wrong identifier", c, id+"x")
	for name, value := range map[string][]byte{"no value": nil, "no sequence": []byte(id), "empty sequence": {0x30, 0}} {
		testutil.Equal(t, "end with "+name, c.extended(endTransaction, value).code, ldap.ResultProtocolError)
	}
	aborted := c.end(false, id)
	testutil.Equal(t, "abort", aborted.code, ldap.ResultSuccess)
	testutil.Equal(t, "abort has no value", aborted.value == nil, true)
	refused("aborted transaction", c, id)

	id = c.begin()
	c.store(id, mail)
	testutil.Equal(t, "login", c.bind(rootDN, rootPW), ldap.ResultSuccess)
	refused("transaction from before the login", c, id)
	checkEntries(t, srv, before)
	c.commit(c.begin())
}

// receiveAborted reads the notice of RFC 5805, 2.4.
func (c *ldapClient) receiveAborted(id string, want ldap.ResultCode) {
	c.t.Helper()
	message := c.receive()
	testutil.Equal(c.t, "message ID of the notice", message.MessageID, 0)
	notice := parseExtended(c.t, message)
	testutil.Equal(c.t, "result of the notice", notice.code, want)
	testutil.Equal(c.t, "name of the notice", notice.name, abortedTransaction)
	testutil.Equal(c.t, "identifier in the notice", string(notice.value), id)
}

// A client that sends everything at once must not commit an incomplete
// transaction.
func TestRefusedUpdateAbortsTheTransaction(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	before := entriesOf(t, srv)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	data := testutil.Must(mail.op.Encode())(t)
	photo := replaceStep(aliceDN, "jpegPhoto", strings.Repeat("x", 6<<20))
	for name, tt := range map[string]struct {
		stored int
		send   func(id string)
		want   ldap.ResultCode
	}{
		"message ID again": {1, func(id string) {
			c.nextID--
			c.send(mail.tag, data, within(id))
		}, ldap.ResultProtocolError},
		"control that is not critical": {1, func(id string) {
			c.send(mail.tag, data, ldap.Control{OID: transactionControl, Value: []byte(id)})
		}, ldap.ResultProtocolError},
		"unreadable update": {1, func(id string) { c.send(mail.tag, data[:len(data)-1], within(id)) }, ldap.ResultProtocolError},
		"unreadable password change": {1, func(id string) {
			c.sendExtended(passwordModify, []byte("x"), within(id))
		}, ldap.ResultProtocolError},
		"unknown critical control": {1, func(id string) {
			c.send(mail.tag, data, within(id), ldap.Control{OID: "1.2.3.4", Criticality: true})
		}, ldap.ResultUnavailableCriticalExtension},
		"too many updates": {1000, func(id string) { c.send(mail.tag, data, within(id)) }, ldap.ResultAdminLimitExceeded},
		"too many bytes": {0, func(id string) {
			c.store(id, photo, photo)
			c.send(photo.tag, testutil.Must(photo.op.Encode())(c.t), within(id))
		}, ldap.ResultAdminLimitExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			c.t = t
			id := c.begin()
			c.store(id, slices.Repeat([]step{mail}, tt.stored)...)
			tt.send(id)
			testutil.Equal(t, "refused update", resultCode(t, c.receive()), tt.want)
			c.receiveAborted(id, tt.want)
			testutil.Equal(t, "end", c.end(true, id).code, ldap.ResultUnwillingToPerform)
			checkEntries(t, srv, before)
		})
	}
	c.t = t
	c.commit(c.begin())
}

// RFC 5805, 2.2: only updates can be part of a transaction. Other operations do not
// disturb it.
func TestOtherOperationsInATransaction(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	id := c.begin()
	c.store(id, replaceStep(aliceDN, "mail", "new@example.com"))
	compare := &ldap.CompareRequest{DN: aliceDN, Attribute: "mail", Value: []byte("alice@example.com")}
	code, _ := c.changed(ldap.ApplicationCompareRequest, compare, within(id))
	testutil.Equal(t, "compare with the control", code, ldap.ResultUnavailableCriticalExtension)
	c.sendExtended(whoAmI, nil, within(id))
	testutil.Equal(t, "Who am I with the control", c.receiveExtended().code, ldap.ResultUnavailableCriticalExtension)
	testutil.Equal(t, "compare", c.request(ldap.ApplicationCompareRequest, compare), ldap.ResultCompareTrue)
	testutil.Equal(t, "change outside", c.replace(bobDN, "mail", "direct@example.com"), ldap.ResultSuccess)
	testutil.Equal(t, "mail of bob", mailOf(t, srv, bobDN), "direct@example.com")
	c.commit(id)
	testutil.Equal(t, "mail of alice", mailOf(t, srv, aliceDN), "new@example.com")
}

func TestTransactionHasTheRightsOfItsUser(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	before := entriesOf(t, srv)
	alice := connectAs(t, srv, aliceDN, userSecret)
	own, foreign := replaceStep(aliceDN, "mail", "new@example.com"), replaceStep(bobDN, "mail", "new@example.com")
	id := alice.begin()
	ids := alice.store(id, own, foreign)
	result := alice.end(true, id)
	testutil.Equal(t, "change of another user", result.code, ldap.ResultInsufficientAccessRights)
	testutil.Equal(t, "failed update", result.failed, ids[1])

	anonymous := connect(t, srv)
	id = anonymous.begin()
	anonymous.store(id, own)
	testutil.Equal(t, "change without a login", anonymous.end(true, id).code, ldap.ResultInsufficientAccessRights)
	checkEntries(t, srv, before)

	id = alice.begin()
	alice.store(id, own)
	alice.commit(id)
	testutil.Equal(t, "own mail", mailOf(t, srv, aliceDN), "new@example.com")
}

// storePassword sends a password change for the transaction.
func (c *ldapClient) storePassword(id string, fields ...any) int {
	c.t.Helper()
	c.sendExtended(passwordModify, passwordRequest(fields...), within(id))
	testutil.Equal(c.t, "answer to the password change", c.receiveExtended().code, ldap.ResultSuccess)
	return c.nextID
}

func TestPasswordChangeInATransaction(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.backend.SetRateLimitConfig(true, 2, time.Hour)
	before := entriesOf(t, srv)
	alice, root := connectWithTLS(t, srv, aliceDN, userSecret), connectWithTLS(t, srv, rootDN, rootPW)
	mail := replaceStep(aliceDN, "mail", "new@example.com")
	for _, tt := range []struct {
		name   string
		client *ldapClient
		fields []any
		want   ldap.ResultCode
	}{
		{"no TLS", connectAs(t, srv, aliceDN, userSecret), []any{nil, userSecret, newSecret}, ldap.ResultConfidentialityRequired},
		{"no new password", alice, []any{nil, userSecret}, ldap.ResultUnwillingToPerform},
		{"password of another user", alice, []any{bobDN, nil, newSecret}, ldap.ResultInsufficientAccessRights},
		{"wrong old password", alice, []any{nil, "wrong", newSecret}, ldap.ResultInvalidCredentials},
	} {
		id := tt.client.begin()
		tt.client.store(id, mail)
		failed := tt.client.storePassword(id, tt.fields...)
		result := tt.client.end(true, id)
		testutil.Equal(t, tt.name, result.code, tt.want)
		testutil.Equal(t, tt.name+": failed update", result.failed, failed)
		checkEntries(t, srv, before)
	}

	id := alice.begin()
	alice.store(id, mail)
	alice.storePassword(id, nil, userSecret, newSecret)
	alice.commit(id)
	testutil.Equal(t, "mail", mailOf(t, srv, aliceDN), "new@example.com")
	testutil.Equal(t, "new password", connect(t, srv).bind(aliceDN, newSecret), ldap.ResultSuccess)

	// Equal passwords must not have equal hashes.
	id = root.begin()
	root.storePassword(id, aliceDN, nil, "Shared-secret-3")
	root.storePassword(id, bobDN, nil, "Shared-secret-3")
	root.commit(id)
	stored := func(dn string) string {
		return string(testutil.Must(srv.backend.GetEntry(dn))(t).GetAttribute("userPassword")[0])
	}
	for _, dn := range []string{aliceDN, bobDN} {
		testutil.Equal(t, "password in plain text", strings.Contains(stored(dn), "Shared-secret-3"), false)
		testutil.Equal(t, "login of "+dn, connect(t, srv).bind(dn, "Shared-secret-3"), ldap.ResultSuccess)
	}
	testutil.Equal(t, "equal hashes", stored(aliceDN) == stored(bobDN), false)
}

// A wrong old password tells as much as a failed login, so it counts as one.
func TestPasswordGuessesInTransactionsLockTheAccount(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules(), withCertificate(t))
	srv.backend.SetRateLimitConfig(true, 2, time.Hour)
	alice := connectWithTLS(t, srv, aliceDN, userSecret)
	change := func(old string) ldap.ResultCode {
		id := alice.begin()
		alice.storePassword(id, nil, old, newSecret)
		return alice.end(true, id).code
	}
	for range 2 {
		testutil.Equal(t, "guess", change("wrong"), ldap.ResultInvalidCredentials)
	}
	testutil.Equal(t, "locked account", srv.backend.IsAccountLocked(aliceDN), true)
	testutil.Equal(t, "right password", change(userSecret), ldap.ResultUnwillingToPerform)
	testutil.NoError(t, srv.backend.UnlockAccount(aliceDN, rootDN))
	testutil.Equal(t, "old password", connect(t, srv).bind(aliceDN, userSecret), ldap.ResultSuccess)
}

// What came before the encryption can be from somebody else on the network.
func TestStartTLSWithAnOpenTransaction(t *testing.T) {
	srv := newDirectoryServer(t, nil, withCertificate(t))
	c := connectTCP(t, srv)
	testutil.Equal(t, "login", c.bind(rootDN, rootPW), ldap.ResultSuccess)
	id := c.begin()
	c.store(id, replaceStep(aliceDN, "mail", "new@example.com"))
	testutil.Equal(t, "StartTLS", c.extended(startTLS, nil).code, ldap.ResultOperationsError)
	testutil.Equal(t, "abort", c.end(false, id).code, ldap.ResultSuccess)
	c.startTLS()
	testutil.Equal(t, "mail", mailOf(t, srv, aliceDN), "alice@example.com")
}

// docs/cluster-design.md, promises 2 and 3: a transaction works on every server,
// and all servers have the same content after it.
func TestTransactionsWorkOnEveryServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	testutil.Equal(t, "add", c.root(c.leader()).add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	c.checkEqual()
	for server := uint64(1); server <= 3; server++ {
		root := c.root(server)
		uid := fmt.Sprintf("user%d", server)
		dn, mail := "uid="+uid+","+usersDN, uid+"@example.com"
		before := entriesOf(t, c.servers[server].LDAPServer)

		id := root.begin()
		ids := root.store(id, addStep(dn, userAttributes(uid)), deleteStep(carolDN))
		result := root.end(true, id)
		testutil.Equal(t, "failed transaction", result.code, ldap.ResultNoSuchObject)
		testutil.Equal(t, "failed update", result.failed, ids[1])
		checkEntries(t, c.servers[server].LDAPServer, before)

		id = root.begin()
		unchanged := step{tag: ldap.ApplicationModifyRequest, op: &ldap.ModifyRequest{Object: aliceDN}}
		ids = root.store(id, addStep(dn, userAttributes(uid)), unchanged, replaceStep(aliceDN, "mail", mail, reading(postReadOID, "mail")))
		result = root.end(true, id)
		testutil.Equal(t, "transaction", result.code, ldap.ResultSuccess)
		checkCopy(t, "copy", result.copies[ids[2]][postReadOID], aliceDN, "mail="+mail)
		testutil.Equal(t, "own write", mailOf(t, c.servers[server].LDAPServer, dn), mail)
		c.checkEqual()
	}
}
