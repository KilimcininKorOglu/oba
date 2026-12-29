package main

import (
	"cmp"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// ldapClient speaks LDAP with a server over the connection code of production.
type ldapClient struct {
	t      *testing.T
	conn   net.Conn
	nextID int
}

// connect opens an anonymous connection to the server.
func connect(t *testing.T, srv *LDAPServer) *ldapClient {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleConnection(serverSide, false)
	}()
	t.Cleanup(func() {
		testutil.Close(t, clientSide)
		<-done
	})
	return &ldapClient{t: t, conn: clientSide}
}

// connectAs opens a connection and logs in.
func connectAs(t *testing.T, srv *LDAPServer, dn, password string) *ldapClient {
	t.Helper()
	c := connect(t, srv)
	testutil.Equal(t, "login of "+dn, c.bind(dn, password), ldap.ResultSuccess)
	return c
}

type encodable interface{ Encode() ([]byte, error) }

func (c *ldapClient) send(tag int, data []byte, controls ...ldap.Control) {
	c.t.Helper()
	c.nextID++
	message := &ldap.LDAPMessage{
		MessageID: c.nextID,
		Operation: &ldap.RawOperation{Tag: tag, Data: data},
		Controls:  controls,
	}
	// A write waits 10 seconds for a leader, so its refusal must still arrive.
	testutil.NoError(c.t, c.conn.SetDeadline(time.Now().Add(30*time.Second)))
	testutil.Must(c.conn.Write(testutil.Must(message.Encode())(c.t)))(c.t)
}

// receive reads one message.
func (c *ldapClient) receive() *ldap.LDAPMessage {
	c.t.Helper()
	read := func(n int) []byte {
		c.t.Helper()
		data := make([]byte, n)
		testutil.Must(io.ReadFull(c.conn, data))(c.t)
		return data
	}
	message := read(2)
	length := int(message[1])
	if length > 127 {
		size := read(length - 128)
		message = append(message, size...)
		length = 0
		for _, b := range size {
			length = length<<8 | int(b)
		}
	}
	return testutil.Must(ldap.ParseLDAPMessage(append(message, read(length)...)))(c.t)
}

func resultCode(t *testing.T, message *ldap.LDAPMessage) ldap.ResultCode {
	t.Helper()
	return ldap.ResultCode(testutil.Must(ber.NewBERDecoder(message.Operation.Data).ReadEnumerated())(t))
}

func (c *ldapClient) request(tag int, op encodable) ldap.ResultCode {
	c.t.Helper()
	code, _ := c.requestResult(tag, op)
	return code
}

// requestResult returns the result code and the matchedDN of the answer.
func (c *ldapClient) requestResult(tag int, op encodable) (ldap.ResultCode, string) {
	c.t.Helper()
	c.send(tag, testutil.Must(op.Encode())(c.t))
	return parseResult(c.t, c.receive())
}

func parseResult(t *testing.T, message *ldap.LDAPMessage) (ldap.ResultCode, string) {
	t.Helper()
	d := ber.NewBERDecoder(message.Operation.Data)
	code := testutil.Must(d.ReadEnumerated())(t)
	return ldap.ResultCode(code), string(testutil.Must(d.ReadOctetString())(t))
}

func (c *ldapClient) bind(dn, password string) ldap.ResultCode {
	c.t.Helper()
	return c.request(ldap.ApplicationBindRequest, &ldap.BindRequest{
		Version: 3, Name: dn, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(password),
	})
}

func (c *ldapClient) add(dn string, attributes map[string]string) ldap.ResultCode {
	c.t.Helper()
	request := &ldap.AddRequest{Entry: dn}
	for name, value := range attributes {
		request.Attributes = append(request.Attributes, ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}})
	}
	return c.request(ldap.ApplicationAddRequest, request)
}

func (c *ldapClient) replace(dn, attribute, value string) ldap.ResultCode {
	c.t.Helper()
	return c.request(ldap.ApplicationModifyRequest, &ldap.ModifyRequest{Object: dn, Changes: []ldap.Modification{{
		Operation: ldap.ModifyOperationReplace,
		Attribute: ldap.Attribute{Type: attribute, Values: [][]byte{[]byte(value)}},
	}}})
}

func (c *ldapClient) delete(dn string) ldap.ResultCode {
	c.t.Helper()
	return c.request(ldap.ApplicationDelRequest, &ldap.DeleteRequest{DN: dn})
}

// searchOptions describe a search below dc=example,dc=com.
type searchOptions struct {
	attributes []string
	sizeLimit  int64
	timeLimit  int64
	typesOnly  bool
	// equal is an attribute and its value. Without it the filter is
	// (objectClass=*).
	equal [2]string
	// filter is an encoded filter that replaces both.
	filter []byte
	// rootDSE makes it a search for the root DSE instead.
	rootDSE bool
	// base replaces dc=example,dc=com.
	base string
	// baseOnly searches the base alone and not the entries below it.
	baseOnly bool
	// belowRoot searches the entries below the root of the tree with this scope.
	belowRoot ldap.SearchScope
	// oneLevel searches the entries directly below the base.
	oneLevel bool
	aliases  ldap.DerefAliases
}

// Encode makes a search a request with one answer, which is right for a search
// that finds nothing.
func (o searchOptions) Encode() ([]byte, error) { return o.encode(), nil }

func (o searchOptions) encode() []byte {
	e := bertest.NewEncoder(256)
	base, scope := cmp.Or(o.base, "dc=example,dc=com"), ldap.ScopeWholeSubtree
	if o.rootDSE || o.baseOnly {
		scope = ldap.ScopeBaseObject
	}
	if o.oneLevel {
		scope = ldap.ScopeSingleLevel
	}
	if o.belowRoot != 0 {
		scope = o.belowRoot
	}
	if o.rootDSE || o.belowRoot != 0 {
		base = ""
	}
	e.WriteOctetString([]byte(base))
	e.WriteEnumerated(int64(scope))
	e.WriteEnumerated(int64(o.aliases))
	e.WriteInteger(o.sizeLimit)
	e.WriteInteger(o.timeLimit)
	e.WriteBoolean(o.typesOnly)
	switch {
	case o.filter != nil:
		e.WriteRaw(o.filter)
	case o.equal[0] == "":
		e.WriteTaggedValue(ldap.FilterTagPresent, false, []byte("objectClass"))
	default:
		pos := e.WriteContextTag(ldap.FilterTagEquality, true)
		e.WriteOctetString([]byte(o.equal[0]))
		e.WriteOctetString([]byte(o.equal[1]))
		e.EndContextTag(pos)
	}
	pos := e.BeginSequence()
	for _, name := range o.attributes {
		e.WriteOctetString([]byte(name))
	}
	e.EndSequence(pos)
	return e.Bytes()
}

// foundEntry holds the attribute values of a search result.
type foundEntry struct {
	dn         string
	attributes map[string][]string
}

func parseEntry(t *testing.T, message *ldap.LDAPMessage) foundEntry {
	t.Helper()
	testutil.Equal(t, "operation", message.Operation.Tag, ldap.ApplicationSearchResultEntry)
	d := ber.NewBERDecoder(message.Operation.Data)
	entry := foundEntry{dn: string(testutil.Must(d.ReadOctetString())(t)), attributes: map[string][]string{}}
	testutil.Must(d.ExpectSequence())(t)
	for d.Remaining() > 0 {
		attribute := testutil.Must(d.ReadSequenceContents())(t)
		name := string(testutil.Must(attribute.ReadOctetString())(t))
		values := []string{}
		testutil.Must(attribute.ExpectSet())(t)
		for attribute.Remaining() > 0 {
			values = append(values, string(testutil.Must(attribute.ReadOctetString())(t)))
		}
		entry.attributes[name] = values
	}
	return entry
}

// search returns the entries and the result code of a search.
func (c *ldapClient) search(options searchOptions) (map[string]foundEntry, ldap.ResultCode) {
	c.t.Helper()
	c.send(ldap.ApplicationSearchRequest, options.encode())
	entries := make(map[string]foundEntry)
	for {
		message := c.receive()
		if message.Operation.Tag == ldap.ApplicationSearchResultDone {
			return entries, resultCode(c.t, message)
		}
		entry := parseEntry(c.t, message)
		entries[entry.dn] = entry
	}
}

func (e foundEntry) names() []string {
	names := make([]string, 0, len(e.attributes))
	for name := range e.attributes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
