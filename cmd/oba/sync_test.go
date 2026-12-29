package main

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// RFC 4533, 2.
const (
	syncRequest = "1.3.6.1.4.1.4203.1.9.1.1"
	syncState   = "1.3.6.1.4.1.4203.1.9.1.2"
	syncDone    = "1.3.6.1.4.1.4203.1.9.1.3"
	syncInfo    = "1.3.6.1.4.1.4203.1.9.1.4"

	refreshOnly       = 1
	refreshAndPersist = 3

	syncRefreshRequired ldap.ResultCode = 4096
)

func syncControl(mode int64, cookie []byte, reload bool) ldap.Control {
	e := bertest.NewEncoder(64)
	pos := e.BeginSequence()
	e.WriteEnumerated(mode)
	if cookie != nil {
		e.WriteOctetString(cookie)
	}
	if reload {
		e.WriteBoolean(true)
	}
	e.EndSequence(pos)
	return ldap.Control{OID: syncRequest, Criticality: true, Value: e.Bytes()}
}

// copiedEntry is an entry or, with uris, a reference.
type copiedEntry struct {
	foundEntry
	uris string
}

// directoryCopy is what a client keeps, by the entryUUID. It follows RFC 4533, 3.3
// and 3.4.
type directoryCopy struct {
	t       *testing.T
	client  *ldapClient
	options searchOptions
	entries map[string]copiedEntry
	cookie  []byte

	named      map[string]bool // In the present refresh
	persisting bool
	received   []string // "add", "modify", "present" and "delete" with the name of the entry
	deletes    bool     // The last refresh had a delete phase.
}

func newCopy(client *ldapClient, options searchOptions) *directoryCopy {
	if options.attributes == nil {
		options.attributes = []string{"*", "+"}
	}
	return &directoryCopy{t: client.t, client: client, options: options, entries: map[string]copiedEntry{}}
}

func (d *directoryCopy) send(mode int64, reload bool, controls ...ldap.Control) {
	d.t.Helper()
	d.named, d.received, d.persisting = map[string]bool{}, nil, false
	d.client.send(ldap.ApplicationSearchRequest, d.options.encode(), append([]ldap.Control{syncControl(mode, d.cookie, reload)}, controls...)...)
}

// poll asks for the changes and returns the result code.
func (d *directoryCopy) poll(controls ...ldap.Control) ldap.ResultCode {
	d.t.Helper()
	d.send(refreshOnly, false, controls...)
	return d.readEnd()
}

func (d *directoryCopy) readEnd() ldap.ResultCode {
	d.t.Helper()
	for {
		if code, over := d.read(); over {
			return code
		}
	}
}

func (d *directoryCopy) mustPoll(controls ...ldap.Control) {
	d.t.Helper()
	testutil.Equal(d.t, "result of the synchronization", d.poll(controls...), ldap.ResultSuccess)
}

// persist starts a search that stays open and reads the refresh.
func (d *directoryCopy) persist(controls ...ldap.Control) {
	d.t.Helper()
	d.send(refreshAndPersist, false, controls...)
	for !d.persisting {
		if code, over := d.read(); over {
			d.t.Fatalf("the search ended with %v", code)
		}
	}
	d.received = nil
}

// read takes one message.
func (d *directoryCopy) read() (code ldap.ResultCode, over bool) {
	d.t.Helper()
	testutil.NoError(d.t, d.client.conn.SetDeadline(time.Now().Add(10*time.Second)))
	message := d.client.receive()
	switch message.Operation.Tag {
	case ldap.ApplicationIntermediateResponse:
		d.readInfo(message.Operation.Data)
	case ldap.ApplicationSearchResultDone:
		return d.readDone(message), true
	default:
		d.readEntry(message)
	}
	return 0, false
}

func valueOf(t *testing.T, message *ldap.LDAPMessage, oid string) *ber.BERDecoder {
	t.Helper()
	for _, control := range message.Controls {
		if control.OID == oid {
			return testutil.Must(ber.NewBERDecoder(control.Value).ReadSequenceContents())(t)
		}
	}
	return nil
}

func (d *directoryCopy) readEntry(message *ldap.LDAPMessage) {
	d.t.Helper()
	state := valueOf(d.t, message, syncState)
	if state == nil {
		d.t.Fatal("an entry has no Sync State Control")
	}
	kind := testutil.Must(state.ReadEnumerated())(d.t)
	id := hex.EncodeToString(testutil.Must(state.ReadOctetString())(d.t))
	var entry copiedEntry
	if message.Operation.Tag == ldap.ApplicationSearchResultReference {
		entry.uris = readURIs(d.t, message.Operation.Data)
	} else {
		entry.foundEntry = parseEntry(d.t, message)
		if uuid := entry.attributes["entryUUID"]; len(uuid) > 0 {
			testutil.Equal(d.t, "ID of "+entry.dn, id, strings.ReplaceAll(uuid[0], "-", ""))
		}
	}
	_, known := d.entries[id]
	word := map[int64]string{1: "add", 2: "modify"}[kind]
	if word == "" || d.persisting && known != (word == "modify") || !d.persisting && word != "add" {
		d.t.Errorf("%s%s has the state %d, known %v, persisting %v", entry.dn, entry.uris, kind, known, d.persisting)
	}
	d.entries[id], d.named[id] = entry, true
	d.received = append(d.received, word+" "+entry.dn+entry.uris)
}

func (d *directoryCopy) readInfo(data []byte) {
	d.t.Helper()
	message := ber.NewBERDecoder(data)
	_, _, name, err := message.ReadTaggedValue()
	testutil.NoError(d.t, err)
	testutil.Equal(d.t, "name of the response", string(name), syncInfo)
	_, _, value, err := message.ReadTaggedValue()
	testutil.NoError(d.t, err)
	choice, _, contents, err := ber.NewBERDecoder(value).ReadTaggedValue()
	testutil.NoError(d.t, err)
	switch choice {
	case 0:
		d.cookie = contents
	case 1, 2:
		d.cookie = testutil.Must(ber.NewBERDecoder(contents).ReadOctetString())(d.t)
		d.endRefresh(choice == 1)
		d.persisting = true
	case 3:
		d.readIDs(ber.NewBERDecoder(contents))
	default:
		d.t.Fatalf("unknown Sync Info Message %d", choice)
	}
}

func (d *directoryCopy) readIDs(set *ber.BERDecoder) {
	d.t.Helper()
	deleted := false
	if class, _, tag, err := set.PeekTag(); err == nil && class == ber.ClassUniversal && tag == ber.TagBoolean {
		deleted = testutil.Must(set.ReadBoolean())(d.t)
	}
	ids := testutil.Must(set.ReadSetContents())(d.t)
	for ids.Remaining() > 0 {
		id := hex.EncodeToString(testutil.Must(ids.ReadOctetString())(d.t))
		entry, known := d.entries[id]
		if !deleted {
			testutil.Equal(d.t, "the client has the unchanged entry "+id, known, true)
			d.named[id] = true
			d.received = append(d.received, "present "+entry.dn+entry.uris)
			continue
		}
		if d.persisting {
			testutil.Equal(d.t, "the client has the deleted entry "+id, known, true)
		}
		delete(d.entries, id)
		d.received = append(d.received, strings.TrimSpace("delete "+entry.dn+entry.uris))
	}
}

func (d *directoryCopy) endRefresh(deletes bool) {
	if d.deletes = deletes; !deletes {
		maps.DeleteFunc(d.entries, func(id string, _ copiedEntry) bool { return !d.named[id] })
	}
}

func (d *directoryCopy) readDone(message *ldap.LDAPMessage) ldap.ResultCode {
	d.t.Helper()
	code := resultCode(d.t, message)
	value := valueOf(d.t, message, syncDone)
	cookie, deletes := []byte(nil), false
	if value != nil && value.Remaining() > 0 {
		cookie = testutil.Must(value.ReadOctetString())(d.t)
	}
	if value != nil && value.Remaining() > 0 {
		deletes = testutil.Must(value.ReadBoolean())(d.t)
	}
	if code == ldap.ResultSuccess && !d.persisting {
		d.endRefresh(deletes)
	}
	if code == ldap.ResultSuccess || code == syncRefreshRequired {
		d.cookie = cookie
	}
	return code
}

// difference compares the copy with a new search of another connection. Only the
// references have no name to compare.
func (d *directoryCopy) difference(reader *ldapClient) string {
	d.t.Helper()
	want, code := reader.search(d.options)
	if code != ldap.ResultSuccess && len(want) > 0 {
		d.t.Fatalf("search: %v", code)
	}
	got := make(map[string]foundEntry)
	for _, entry := range d.entries {
		got[entry.dn] = entry.foundEntry
	}
	if len(got) == len(d.entries) && reflect.DeepEqual(got, want) {
		return ""
	}
	return fmt.Sprintf("copy = %v, want %v", got, want)
}

func (d *directoryCopy) check(what string, reader *ldapClient) {
	d.t.Helper()
	if difference := d.difference(reader); difference != "" {
		d.t.Fatalf("%s: %s", what, difference)
	}
}

// catchUp reads until the copy is equal to the directory.
func (d *directoryCopy) catchUp(what string, reader *ldapClient) {
	d.t.Helper()
	for d.difference(reader) != "" {
		if code, over := d.read(); over {
			d.t.Fatalf("%s: the search ended with %v: %s", what, code, d.difference(reader))
		}
	}
}

func (d *directoryCopy) checkReceived(what string, want ...string) {
	d.t.Helper()
	got := slices.Sorted(slices.Values(d.received))
	if slices.Sort(want); !slices.Equal(got, want) {
		d.t.Errorf("%s: received %q, want %q", what, got, want)
	}
}

// do makes a change that must succeed.
func (c *ldapClient) do(s step) {
	c.t.Helper()
	code, _ := c.changed(s.tag, s.op, s.controls...)
	testutil.Equal(c.t, fmt.Sprintf("result of %+v", s.op), code, ldap.ResultSuccess)
}

// randomChange changes something below the example directory. It can fail, for
// example because the entry does not exist.
func randomChange(random *rand.Rand) step {
	unit := func() string { return fmt.Sprintf("ou=unit%d,%s", random.IntN(3), exampleDN) }
	name := func() string { return fmt.Sprintf("cn=item%d", random.IntN(8)) }
	entry := func() string { return name() + "," + unit() }
	switch random.IntN(8) {
	case 0:
		return addStep(unit(), map[string]string{"objectClass": "organizationalUnit"})
	case 1, 2, 3:
		return addStep(entry(), map[string]string{"objectClass": "device", "description": []string{"shown", "hidden"}[random.IntN(2)]})
	case 4:
		return deleteStep(entry())
	case 5:
		return renameStep(entry(), name())
	case 6: // The whole tree gets other names.
		return renameStep(unit(), fmt.Sprintf("ou=unit%d", random.IntN(3)))
	}
	return replaceStep(entry(), "description", []string{"shown", "hidden", "Shown"}[random.IntN(3)])
}

// RFC 4533, 3.3.2 a: the copy becomes equal to the content, whatever happened
// between two requests.
func TestCopyFollowsTheDirectory(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	reader := connectAs(t, srv, aliceDN, userSecret)
	var refreshes []func(what string)
	for i, options := range []searchOptions{{}, {equal: [2]string{"description", "shown"}}, {oneLevel: true}} {
		polled := newCopy(connectAs(t, srv, aliceDN, userSecret), options)
		open := newCopy(connectAs(t, srv, aliceDN, userSecret), options)
		open.persist()
		refreshes = append(refreshes, func(what string) {
			polled.mustPoll()
			polled.check(fmt.Sprintf("%s, poll %d", what, i), reader)
		}, func(what string) {
			open.catchUp(fmt.Sprintf("%s, open search %d", what, i), reader)
		})
	}
	successes := 0
	for round := range 60 {
		for range random.IntN(12) {
			s := randomChange(random)
			if code, _ := root.changed(s.tag, s.op); code == ldap.ResultSuccess {
				successes++
			}
		}
		for _, refresh := range refreshes {
			if round == 59 || random.IntN(3) == 0 {
				refresh(fmt.Sprintf("round %d", round))
			}
		}
	}
	if successes < 50 {
		t.Errorf("only %d changes had an effect", successes)
	}
}

// RFC 4533, 3.3.2 and 3.9.
func TestUpdateHoldsOnlyChanges(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	d := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{base: usersDN})
	d.mustPoll()
	testutil.Equal(t, "delete phase of the first answer", d.deletes, false)
	d.checkReceived("first answer", "add "+usersDN, "add "+aliceDN, "add "+bobDN)

	d.mustPoll()
	d.checkReceived("without a change")
	testutil.Equal(t, "delete phase without a change", d.deletes, true)

	root.do(replaceStep(bobDN, "mail", "new@example.com"))
	root.do(replaceStep(bobDN, "mail", "newer@example.com"))
	root.do(addCarolStep())
	root.do(deleteStep(aliceDN))
	d.mustPoll()
	d.checkReceived("after changes", "add "+bobDN, "add "+carolDN, "delete "+aliceDN)
	for id, entry := range d.entries {
		if _, shown := entry.attributes["userPassword"]; shown {
			t.Errorf("entry %s shows a password", id)
		}
	}

	// A new entry with an old name is another entry.
	root.do(addStep(aliceDN, userAttributes("alice")))
	d.mustPoll()
	d.checkReceived("after the name came back", "add "+aliceDN)
	d.check("copy", root)
}

// docs/ldap-design.md: a client that was away for longer than the list of changes
// gets the IDs of the unchanged entries, and not their content.
func TestLongAbsenceSendsNoEntryAgain(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	root.do(addCarolStep())
	d := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{base: usersDN})
	d.mustPoll()

	root.do(deleteStep(carolDN))
	for i := range 11 { // Together more than the 10,000 changes of the list
		id := root.begin()
		steps := make([]step, 1000)
		for j := range steps {
			steps[j] = replaceStep(bobDN, "description", fmt.Sprintf("change %d of round %d", j, i))
		}
		root.store(id, steps...)
		root.commit(id)
	}
	d.mustPoll()
	testutil.Equal(t, "delete phase", d.deletes, false)
	d.checkReceived("after a long time", "present "+usersDN, "present "+aliceDN, "add "+bobDN)
	d.check("copy", root)
	d.mustPoll()
	d.checkReceived("after that")
}

// changeCookie changes the data in a cookie, which is base64 text.
func changeCookie(t *testing.T, cookie []byte, change func([]byte) []byte) []byte {
	t.Helper()
	data := testutil.Must(base64.RawURLEncoding.DecodeString(string(cookie)))(t)
	return []byte(base64.RawURLEncoding.EncodeToString(change(data)))
}

// docs/ldap-design.md: a cookie of other content or other data says nothing.
func TestCookieOfOtherContentIsRefused(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	options := searchOptions{base: usersDN}
	d := newCopy(connectAs(t, srv, aliceDN, userSecret), options)
	d.mustPoll()
	cookie := d.cookie
	forged := func(change func([]byte) []byte) []byte { return changeCookie(t, cookie, change) }
	refused := func(what string, dn, password string, options searchOptions, cookie []byte) {
		t.Helper()
		other := newCopy(connectAs(t, srv, dn, password), options)
		other.cookie = cookie
		testutil.Equal(t, what, other.poll(), syncRefreshRequired)
		other.checkReceived(what)
		testutil.Equal(t, what+": length of the cookie", len(other.cookie), 0)

		other.cookie = cookie
		other.send(refreshOnly, true)
		testutil.Equal(t, what+" with reloadHint", other.readEnd(), ldap.ResultSuccess)
		testutil.Equal(t, what+": delete phase", other.deletes, false)
		other.check(what, connectAs(t, srv, dn, password))
	}
	refused("another user", bobDN, userSecret, options, cookie)
	refused("the root account", rootDN, rootPW, options, cookie)
	refused("another base", aliceDN, userSecret, searchOptions{}, cookie)
	refused("another scope", aliceDN, userSecret, searchOptions{base: usersDN, oneLevel: true}, cookie)
	refused("another filter", aliceDN, userSecret, searchOptions{base: usersDN, equal: [2]string{"uid", "bob"}}, cookie)
	refused("other attributes", aliceDN, userSecret, searchOptions{base: usersDN, attributes: []string{"cn", "entryUUID"}}, cookie)
	refused("no cookie of the server", aliceDN, userSecret, options, []byte("rid=001"))
	refused("a cut cookie", aliceDN, userSecret, options, cookie[:len(cookie)-1])
	refused("a longer cookie", aliceDN, userSecret, options, forged(func(c []byte) []byte { return append(c, 0) }))
	refused("another origin", aliceDN, userSecret, options, forged(func(c []byte) []byte { c[2] ^= 1; return c }))
	refused("another hash", aliceDN, userSecret, options, forged(func(c []byte) []byte { c[len(c)-1] ^= 1; return c }))

	// Other limits do not change the content.
	limited := newCopy(connectAs(t, srv, aliceDN, userSecret), searchOptions{base: "OU=Users,DC=example,DC=com", sizeLimit: 9, timeLimit: 9})
	limited.cookie = cookie
	limited.mustPoll()
	limited.checkReceived("other limits")

	testutil.NoError(t, srv.aclManager.Change(acl.InsertRule(acl.NewACL(bobDN, aliceDN, acl.Read).WithDeny(true), 0)))
	refused("other rules", aliceDN, userSecret, options, cookie)
}

// docs/ldap-design.md: a server that is behind never says that nothing changed.
func TestServerBehindTheCookieIsBusy(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	d := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{base: usersDN, timeLimit: 1})
	d.mustPoll()
	// Version, length and origin come before the position, which is still one byte.
	ahead := func(steps byte) []byte {
		return changeCookie(t, d.cookie, func(c []byte) []byte { c[18] += steps; return c })
	}
	good := d.cookie
	d.cookie = ahead(50)
	testutil.Equal(t, "position ahead", d.poll(), ldap.ResultBusy)

	d.cookie = good
	d.mustPoll()
	d.cookie = ahead(2)
	d.send(refreshOnly, false)
	root.do(replaceStep(bobDN, "mail", "one@example.com"))
	root.do(replaceStep(bobDN, "mail", "two@example.com"))
	testutil.Equal(t, "position reached while the client waits", d.readEnd(), ldap.ResultSuccess)
	// The server also writes to the log on its own, so the position can come before
	// the last change.
	if len(d.received) > 0 {
		d.checkReceived("after the position of the cookie", "add "+bobDN)
	}
}

// RFC 4533, 3.4.2: the state tells if the entry was in the content before.
func TestOpenSearchTellsHowTheContentChanged(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	options := searchOptions{equal: [2]string{"description", "shown"}}
	first := newCopy(connectAs(t, srv, rootDN, rootPW), options)
	first.mustPoll()
	root.do(replaceStep(aliceDN, "description", "shown"))

	d := newCopy(connectAs(t, srv, rootDN, rootPW), options)
	d.cookie = first.cookie // The server has to find out what the content was.
	d.persist()
	for _, tt := range []struct {
		change step
		want   string
	}{
		{replaceStep(bobDN, "description", "shown"), "add " + bobDN},
		{replaceStep(bobDN, "mail", "new@example.com"), "modify " + bobDN},
		{replaceStep(aliceDN, "mail", "new@example.com"), "modify " + aliceDN},
		{replaceStep(aliceDN, "description", "hidden"), "delete " + aliceDN},
		{replaceStep(aliceDN, "description", "shown"), "add " + aliceDN},
		{renameStep(bobDN, "uid=robert"), "modify uid=robert," + usersDN},
		{deleteStep("uid=robert," + usersDN), "delete uid=robert," + usersDN},
	} {
		root.do(replaceStep(usersDN, "description", "hidden")) // Never a part of the content
		root.do(tt.change)
		d.catchUp(tt.want, root)
		d.checkReceived(tt.want, tt.want)
		d.received = nil
	}

	// A cookie of the open search is good for the next request.
	id := d.client.nextID
	root.do(replaceStep(aliceDN, "mail", "last@example.com"))
	d.catchUp("last change", root)
	d.read() // The cookie comes after the entry.
	d.client.sendCancel(id)
	d.client.receiveCanceled(id)
	d.mustPoll()
	d.checkReceived("after the cancel request")
}

// docs/ldap-design.md: the open search ends when the server cannot follow the content
// any more, or when the client may not have it.
func TestOpenSearchEnds(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(srv *LDAPServer, root *ldapClient)
		want   ldap.ResultCode
	}{
		"other rules": {func(srv *LDAPServer, _ *ldapClient) {
			testutil.NoError(t, srv.aclManager.Change(acl.InsertRule(acl.NewACL(bobDN, aliceDN, acl.Read).WithDeny(true), 0)))
		}, syncRefreshRequired},
		"other schema": {func(srv *LDAPServer, _ *ldapClient) {
			testutil.NoError(t, srv.backend.AddDefinitions(t.Context(), testutil.Must(os.ReadFile(exampleSchemaFile))(t)))
		}, syncRefreshRequired},
		"renamed base": {func(_ *LDAPServer, root *ldapClient) { root.do(renameStep(groupsDN, "ou=teams")) }, ldap.ResultNoSuchObject},
		"deleted base": {func(_ *LDAPServer, root *ldapClient) { root.do(deleteStep(groupsDN)) }, ldap.ResultNoSuchObject},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newDirectoryServer(t, exampleRules())
			d := newCopy(connectAs(t, srv, aliceDN, userSecret), searchOptions{base: groupsDN})
			d.persist()
			tt.change(srv, connectAs(t, srv, rootDN, rootPW))
			testutil.Equal(t, "result", d.readEnd(), tt.want)
			d.checkReceived("before the end")
		})
	}
}

// An administrator closes the account of the client, or takes back its right to work
// for a user. The open search must send nothing after that.
func TestOpenSearchEndsWithItsRights(t *testing.T) {
	srv := newDirectoryServer(t, proxyRules())
	root := connectAs(t, srv, rootDN, rootPW)
	program := newCopy(connectAs(t, srv, bobDN, userSecret), searchOptions{base: usersDN})
	program.persist(actingAs(aliceDN))
	testutil.NoError(t, srv.aclManager.Change(acl.RemoveRule(0)))
	testutil.Equal(t, "result without the right", program.readEnd(), ldap.ResultAuthorizationDenied)
	program.checkReceived("without the right")

	user := newCopy(connectAs(t, srv, aliceDN, userSecret), searchOptions{base: usersDN})
	user.persist()
	root.do(replaceStep(aliceDN, "obaDisabled", "TRUE"))
	user.client.checkDisconnected()
}

// The ID of an entry that the user could never find must stay hidden.
func TestSynchronizationHidesOtherEntries(t *testing.T) {
	rules := exampleRules()[:1]
	srv := newDirectoryServer(t, rules)
	root := connectAs(t, srv, rootDN, rootPW)
	manager := srv.aclManager
	testutil.NoError(t, manager.Change(acl.InsertRule(acl.NewACL(usersDN, aliceDN, acl.Read|acl.Search), 0)))
	testutil.NoError(t, manager.Change(acl.InsertRule(acl.NewACL(bobDN, aliceDN, acl.All).WithDeny(true), 0)))
	d := newCopy(connectAs(t, srv, aliceDN, userSecret), searchOptions{base: usersDN})
	d.mustPoll()
	d.checkReceived("first answer", "add "+usersDN, "add "+aliceDN)

	root.do(replaceStep(bobDN, "mail", "new@example.com"))
	root.do(deleteStep(bobDN))
	root.do(addStep("cn=team,"+groupsDN, map[string]string{"objectClass": "groupOfNames", "member": aliceDN}))
	d.mustPoll()
	d.checkReceived("after hidden changes")
}

// RFC 4533, 3.3.1: a reference has the ID of its referral entry.
func TestCopyHoldsReferences(t *testing.T) {
	srv := newReferralServer(t, nil)
	root := connectAs(t, srv, rootDN, rootPW)
	references := func(d *directoryCopy) (found []string) {
		for _, entry := range d.entries {
			if entry.uris != "" {
				found = append(found, entry.uris)
			}
			if strings.HasSuffix(entry.dn, partnerDN) {
				t.Errorf("the copy has %s", entry.dn)
			}
		}
		slices.Sort(found)
		return found
	}
	d := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{})
	d.mustPoll()
	testutil.Equal(t, "references", len(references(d)), 2)

	code, _ := root.ask(ldap.ApplicationModifyRequest, replaceStep(branchDN, "ref", "ldap://new.example.com/").op, manage())
	testutil.Equal(t, "new ref", code, ldap.ResultSuccess)
	code, _ = root.ask(ldap.ApplicationModifyRequest, replaceStep(partnerUser, "mail", "hidden@example.com").op, manage())
	testutil.Equal(t, "change below the referral", code, ldap.ResultSuccess)
	d.mustPoll()
	testutil.Equal(t, "messages", len(d.received), 1)
	if found := references(d); len(found) != 2 || !slices.ContainsFunc(found, func(uri string) bool { return strings.HasPrefix(uri, "ldap://new.example.com/") }) {
		t.Errorf("references = %q", found)
	}

	code, _ = root.ask(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: branchDN}, manage())
	testutil.Equal(t, "delete the referral", code, ldap.ResultSuccess)
	d.mustPoll()
	testutil.Equal(t, "references after the delete", len(references(d)), 1)

	// With the control, a referral entry is a normal one.
	all := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{})
	all.mustPoll(manage())
	testutil.Equal(t, "entry below the referral", slices.Contains(all.received, "add "+partnerUser), true)
}

// RFC 4533, 3.5, and docs/ldap-design.md.
func TestSynchronizationRefusals(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	users := searchOptions{base: usersDN}
	value := func(contents ...byte) ldap.Control {
		return ldap.Control{OID: syncRequest, Criticality: true, Value: append([]byte{0x30, byte(len(contents))}, contents...)}
	}
	valid := syncControl(refreshOnly, nil, false)
	for name, tt := range map[string]struct {
		options  searchOptions
		controls []ldap.Control
		want     ldap.ResultCode
	}{
		"aliases in the search": {searchOptions{base: usersDN, aliases: ldap.DerefInSearching}, []ldap.Control{valid}, ldap.ResultProtocolError},
		"all aliases":           {searchOptions{base: usersDN, aliases: ldap.DerefAlways}, []ldap.Control{valid}, ldap.ResultProtocolError},
		"no value":              {users, []ldap.Control{{OID: syncRequest, Criticality: true}}, ldap.ResultProtocolError},
		"no mode":               {users, []ldap.Control{value()}, ldap.ResultProtocolError},
		"mode 2":                {users, []ldap.Control{value(0x0A, 1, 2)}, ldap.ResultProtocolError},
		"more data":             {users, []ldap.Control{value(0x0A, 1, 1, 0x02, 1, 1)}, ldap.ResultProtocolError},
		"root DSE":              {searchOptions{rootDSE: true}, []ldap.Control{valid}, ldap.ResultUnwillingToPerform},
		"schema":                {searchOptions{base: "cn=subschema", baseOnly: true}, []ldap.Control{valid}, ldap.ResultUnwillingToPerform},
		"missing base":          {searchOptions{base: "ou=missing," + exampleDN}, []ldap.Control{valid}, ldap.ResultNoSuchObject},
		"pages":                 {users, []ldap.Control{valid, pageControl(2, nil)}, ldap.ResultUnavailableCriticalExtension},
		"order":                 {users, []ldap.Control{valid, critical(sortControl(sortKey{attribute: "uid", rule: "caseIgnoreOrderingMatch"}))}, ldap.ResultUnavailableCriticalExtension},
		"persistent search":     {users, []ldap.Control{valid, persistentSearch()}, ldap.ResultUnavailableCriticalExtension},
		"false assertion":       {users, []ldap.Control{valid, asserting(equals("ou", "other"))}, ldap.ResultAssertionFailed},
	} {
		t.Run(name, func(t *testing.T) {
			c := connectAs(t, srv, rootDN, rootPW)
			c.send(ldap.ApplicationSearchRequest, tt.options.encode(), tt.controls...)
			answer := c.receive()
			testutil.Equal(t, "operation", answer.Operation.Tag, ldap.ApplicationSearchResultDone)
			testutil.Equal(t, "result", resultCode(t, answer), tt.want)
		})
	}

	limited := newCopy(connectAs(t, srv, rootDN, rootPW), searchOptions{base: usersDN, sizeLimit: 2})
	testutil.Equal(t, "size limit", limited.poll(), ldap.ResultSizeLimitExceeded)
	testutil.Equal(t, "entries up to the limit", len(limited.received), 2)
	hidden := newCopy(connectAs(t, srv, aliceDN, userSecret), users)
	testutil.Equal(t, "a user without rights", hidden.poll(), ldap.ResultNoSuchObject)
}

// docs/cluster-design.md, "Recent Changes": the cookie is good on each server.
func TestCookieIsGoodOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	leader := c.leader()
	root := c.root(leader)
	root.do(addStep(aliceDN, userAttributes("alice")))
	root.do(addStep(bobDN, userAttributes("bob")))
	c.checkEqual()

	options := searchOptions{base: usersDN}
	d := newCopy(c.root(leader), options)
	d.mustPoll()
	for i, id := range []uint64{1, 2, 3} {
		mail := fmt.Sprintf("bob%d@example.com", i)
		c.root(id).do(replaceStep(bobDN, "mail", mail))
		for server := range c.servers {
			next := newCopy(c.root(server), options)
			next.entries, next.cookie = maps.Clone(d.entries), d.cookie
			next.mustPoll()
			if len(next.received) == 0 { // This server did not have the change yet.
				waitFor(t, "the change", func() bool { next.mustPoll(); return len(next.received) > 0 })
			}
			next.checkReceived(fmt.Sprintf("server %d", server), "add "+bobDN)
		}
		d.client = c.root(id)
		d.mustPoll()
	}

	c.stop(leader)
	next := c.leader()
	c.root(next).do(deleteStep(aliceDN))
	d.client = c.root(next)
	d.mustPoll()
	d.checkReceived("after the loss of the leader", "delete "+aliceDN)
	d.check("copy", c.root(next))
}
