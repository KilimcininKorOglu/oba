package main

import (
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

const unknownControl = "1.2.3.4.5"

// controlRequest is a request that succeeds without a control.
type controlRequest struct {
	name        string
	tag, answer int
	data        []byte
	want        ldap.ResultCode
}

// controlRequests returns one request of each operation with a response, in an
// order in which all succeed.
func controlRequests(t *testing.T) []controlRequest {
	t.Helper()
	encode := func(op encodable) []byte { return testutil.Must(op.Encode())(t) }
	extended := bertest.NewEncoder(64)
	extended.WriteTaggedValue(0, false, []byte(whoAmI))
	carol := &ldap.AddRequest{Entry: carolDN}
	for name, value := range userAttributes("carol") {
		carol.Attributes = append(carol.Attributes, ldap.Attribute{Type: name, Values: [][]byte{[]byte(value)}})
	}
	return []controlRequest{
		{"add", ldap.ApplicationAddRequest, ldap.ApplicationAddResponse, encode(carol), ldap.ResultSuccess},
		{"modify", ldap.ApplicationModifyRequest, ldap.ApplicationModifyResponse,
			encode(&ldap.ModifyRequest{Object: aliceDN, Changes: []ldap.Modification{{
				Operation: ldap.ModifyOperationReplace,
				Attribute: ldap.Attribute{Type: "mail", Values: [][]byte{[]byte("new@example.com")}},
			}}}), ldap.ResultSuccess},
		{"compare", ldap.ApplicationCompareRequest, ldap.ApplicationCompareResponse,
			encode(&ldap.CompareRequest{DN: aliceDN, Attribute: "sn", Value: []byte("Smith")}), ldap.ResultCompareTrue},
		{"extended", ldap.ApplicationExtendedRequest, ldap.ApplicationExtendedResponse, extended.Bytes(), ldap.ResultSuccess},
		{"search", ldap.ApplicationSearchRequest, ldap.ApplicationSearchResultDone,
			searchOptions{equal: [2]string{"cn", "nobody"}}.encode(), ldap.ResultSuccess},
		{"move", ldap.ApplicationModifyDNRequest, ldap.ApplicationModifyDNResponse,
			encode(&ldap.ModifyDNRequest{Entry: aliceDN, NewRDN: "uid=alicia", DeleteOldRDN: true}), ldap.ResultSuccess},
		{"delete", ldap.ApplicationDelRequest, ldap.ApplicationDelResponse,
			encode(&ldap.DeleteRequest{DN: bobDN}), ldap.ResultSuccess},
		{"bind", ldap.ApplicationBindRequest, ldap.ApplicationBindResponse, encode(&ldap.BindRequest{
			Version: 3, Name: rootDN, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(rootPW),
		}), ldap.ResultSuccess},
	}
}

// RFC 4511, 4.1.11: with a critical control that the server does not know, or
// that does not fit the operation, the server must not perform the operation.
func TestCriticalControlsStopTheOperation(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	reader := connectAs(t, srv, rootDN, rootPW)
	before, code := reader.search(searchOptions{})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)

	for _, request := range controlRequests(t) {
		oids := []string{unknownControl}
		if request.tag != ldap.ApplicationSearchRequest {
			oids = append(oids, server.PersistentSearchOID)
		}
		for _, oid := range oids {
			t.Run(request.name+" "+oid, func(t *testing.T) {
				c := connectAs(t, srv, rootDN, rootPW)
				c.send(request.tag, request.data,
					ldap.Control{OID: "1.2.3.4.6"}, ldap.Control{OID: oid, Criticality: true})
				answer := c.receive()
				testutil.Equal(t, "operation", answer.Operation.Tag, request.answer)
				testutil.Equal(t, "message ID", answer.MessageID, c.nextID)
				testutil.Equal(t, "result", resultCode(t, answer), ldap.ResultUnavailableCriticalExtension)
			})
		}
	}
	after, code := reader.search(searchOptions{})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	if !reflect.DeepEqual(after, before) {
		t.Errorf("entries = %v, want %v", after, before)
	}
}

// RFC 4511, 4.1.11: the server must ignore such a control when it is not critical.
func TestOtherControlsAreIgnored(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	for _, request := range controlRequests(t) {
		controls := []ldap.Control{{OID: unknownControl, Value: []byte{0, 1}}}
		if request.tag != ldap.ApplicationSearchRequest {
			controls = append(controls, ldap.Control{OID: server.PersistentSearchOID})
		}
		c.send(request.tag, request.data, controls...)
		answer := c.receive()
		testutil.Equal(t, request.name+": operation", answer.Operation.Tag, request.answer)
		testutil.Equal(t, request.name+": result", resultCode(t, answer), request.want)
	}
}

// RFC 4513, 4: the session is anonymous from the bind request on, also when the
// bind fails.
func TestRefusedBindEndsTheLogin(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	if user := c.extended(whoAmI, nil); len(user.value) == 0 {
		t.Fatal("the login has no user")
	}
	c.send(ldap.ApplicationBindRequest, testutil.Must((&ldap.BindRequest{
		Version: 3, Name: rootDN, AuthMethod: ldap.AuthMethodSimple, SimplePassword: []byte(rootPW),
	}).Encode())(t), ldap.Control{OID: unknownControl, Criticality: true})
	testutil.Equal(t, "bind", resultCode(t, c.receive()), ldap.ResultUnavailableCriticalExtension)
	testutil.Equal(t, "user after the bind", string(c.extended(whoAmI, nil).value), "")
}

// RFC 4511, 4.1.11, 4.3 and 4.11: an abandon request gets no response, and the
// criticality on an unbind request has no meaning.
func TestCriticalControlsWithoutResponse(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	critical := ldap.Control{OID: unknownControl, Criticality: true}
	c.send(ldap.ApplicationAbandonRequest, testutil.Must((&ldap.AbandonRequest{MessageID: 1}).Encode())(t), critical)
	// extended checks the ID of the answer, so an answer to the abandon fails here.
	testutil.Equal(t, "next request", c.extended(whoAmI, nil).code, ldap.ResultSuccess)

	c.send(ldap.ApplicationUnbindRequest, nil, critical)
	if n, err := c.conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("read after the unbind = %d bytes, %v, want EOF", n, err)
	}
}
