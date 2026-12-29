package main

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4511, 4.1.1: when the server cannot read the envelope of a message, or the
// message is no request, it sends a Notice of Disconnection with protocolError and
// ends the session. 4.1.1.1: the message ID of a request is not 0.
func TestInvalidMessageEndsTheSession(t *testing.T) {
	l := startLiveServer(t)
	for name, message := range map[string][]byte{
		"no sequence":               {0x16},
		"indefinite length":         {0x30, 0x80},
		"larger than the limit":     {0x30, 0x84, 0x7F, 0xFF, 0xFF, 0xFF},
		"empty":                     {0x30, 0x00},
		"message ID of other type":  {0x30, 0x06, 0x04, 0x01, 0x01, 0x4A, 0x01, 'x'},
		"negative message ID":       {0x30, 0x06, 0x02, 0x01, 0xFF, 0x4A, 0x01, 'x'},
		"message ID 0":              {0x30, 0x06, 0x02, 0x01, 0x00, 0x4A, 0x01, 'x'},
		"no operation":              {0x30, 0x03, 0x02, 0x01, 0x01},
		"operation of other class":  {0x30, 0x05, 0x02, 0x01, 0x01, 0x05, 0x00},
		"response":                  {0x30, 0x05, 0x02, 0x01, 0x01, 0x61, 0x00},
		"unknown operation":         {0x30, 0x05, 0x02, 0x01, 0x01, 0x75, 0x00},
		"operation without its end": {0x30, 0x05, 0x02, 0x01, 0x01, 0x4A, 0x05},
		"delete as a sequence":      {0x30, 0x06, 0x02, 0x01, 0x01, 0x6A, 0x01, 'x'},
		"control without a type":    {0x30, 0x0D, 0x02, 0x01, 0x01, 0x4A, 0x01, 'x', 0xA0, 0x05, 0x30, 0x03, 0x01, 0x01, 0xFF},
	} {
		t.Run(name, func(t *testing.T) {
			c := dialLDAP(t, l.config.Server.Address)
			testutil.Must(c.conn.Write(message))(t)
			c.receiveNotice(ldap.ResultProtocolError)
		})
	}
	testutil.Equal(t, "another client", dialLDAP(t, l.config.Server.Address).works(), ldap.ResultSuccess)
}

// RFC 4511, 4.1.1: an error inside a request gets a response, and the session goes on.
func TestInvalidRequestGetsAResponse(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	newDN := "uid=new,ou=users,dc=example,dc=com"

	// RFC 4511, 4.5.1: both limits are INTEGER (0 .. maxInt).
	for name, options := range map[string]searchOptions{
		"negative sizeLimit": {sizeLimit: -1}, "sizeLimit above maxInt": {sizeLimit: 1 << 31},
		"negative timeLimit": {timeLimit: -1}, "timeLimit above maxInt": {timeLimit: 1 << 31},
	} {
		_, code := c.search(options)
		testutil.Equal(t, name, code, ldap.ResultProtocolError)
	}
	// RFC 4511, 4.7: an attribute of an add request has at least one value.
	testutil.Equal(t, "add of an attribute without a value", c.request(ldap.ApplicationAddRequest, &ldap.AddRequest{
		Entry: newDN,
		Attributes: []ldap.Attribute{
			{Type: "objectClass", Values: [][]byte{[]byte("inetOrgPerson")}},
			{Type: "sn", Values: [][]byte{[]byte("New")}}, {Type: "cn", Values: [][]byte{[]byte("New")}}, {Type: "mail"},
		},
	}), ldap.ResultProtocolError)
	if _, err := srv.backend.As(rootDN).Get(newDN); err == nil {
		t.Error("the refused entry exists")
	}
	testutil.Equal(t, "session", c.works(), ldap.ResultSuccess)
}
