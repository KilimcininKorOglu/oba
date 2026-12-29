package server

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// wrongLengths holds messages whose length RFC 4511 or the size limit does not
// allow.
var wrongLengths = map[string][]byte{
	"negative as int64":  append([]byte{0x30, 0x88}, bytes.Repeat([]byte{0xFF}, 8)...),
	"smallest int64":     {0x30, 0x88, 0x80, 0, 0, 0, 0, 0, 0, 0},
	"zero after 8 bytes": {0x30, 0x89, 1, 0, 0, 0, 0, 0, 0, 0, 0},
	"126 octets":         append([]byte{0x30, 0xFE}, bytes.Repeat([]byte{0xFF}, 126)...),
	"above the limit":    {0x30, 0x84, 0x7F, 0xFF, 0xFF, 0xFF},
	"indefinite":         {0x30, 0x80},
}

// serveConnections runs the message loop for each connection of the listener.
func serveConnections(t *testing.T, listener net.Listener) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				done <- err
				return
			}
			go NewConnection(conn, &Server{Handler: NewHandler()}).Handle()
		}
	}()
	t.Cleanup(func() {
		testutil.NoError(t, listener.Close())
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("accept: %v", err)
		}
	})
}

func testCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	cert, key, err := generateTestCertificate()
	testutil.NoError(t, err)
	return testutil.Must(tls.X509KeyPair(cert, key))(t)
}

// A client that is not logged in must not stop the server with a wrong length.
func TestWrongLengthEndsOnlyItsConnection(t *testing.T) {
	plain := testutil.Must(net.Listen("tcp", "127.0.0.1:0"))(t)
	secure := testutil.Must(tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{testCertificate(t)}, MinVersion: tls.VersionTLS12,
	}))(t)
	serveConnections(t, plain)
	serveConnections(t, secure)

	dials := map[string]func() (net.Conn, error){
		"LDAP": func() (net.Conn, error) { return net.Dial("tcp", plain.Addr().String()) },
		"LDAPS": func() (net.Conn, error) {
			return tls.Dial("tcp", secure.Addr().String(), &tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- the test has its own certificate
		},
	}
	for protocol, dial := range dials {
		for name, message := range wrongLengths {
			t.Run(protocol+" "+name, func(t *testing.T) {
				// RFC 4511, 4.1.1: the client gets a Notice of Disconnection.
				notice := testutil.Must(ldap.ParseLDAPMessage(exchange(t, dial, message)))(t)
				testutil.Equal(t, "notice", messageResult(t, notice, 0), ldap.ResultProtocolError)
				conn := testutil.Must(dial())(t)
				defer testutil.Close(t, conn)
				testutil.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
				testutil.Must(conn.Write(createBindRequestMessage(1, 3, "", "")))(t)
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					t.Errorf("the next connection gets no answer: %v", err)
				}
			})
		}
	}
}

// exchange sends the data and returns all that the server sends until it closes
// the connection.
func exchange(t *testing.T, dial func() (net.Conn, error), data []byte) []byte {
	t.Helper()
	conn := testutil.Must(dial())(t)
	defer testutil.Close(t, conn)
	testutil.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	testutil.Must(conn.Write(data))(t)
	answer, err := io.ReadAll(conn)
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatal("the server keeps the connection open")
	}
	return answer
}

// A length costs memory only when its data arrives.
func TestLengthWithoutDataCostsNoMemory(t *testing.T) {
	mock := newMockConn()
	conn := NewConnection(mock, nil)
	mock.setReadData([]byte{0x30, 0x84, 0x01, 0x00, 0x00, 0x00, 0x02}) // MaxMessageSize

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := conn.ReadMessage()
	runtime.ReadMemStats(&after)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want %v", err, io.ErrUnexpectedEOF)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 {
		t.Errorf("the message used %d bytes of memory", used)
	}
}

// X.690, 8.1.3.5: a long form length can have leading zero octets.
func TestLengthWithLeadingZeros(t *testing.T) {
	message := createBindRequestMessage(7, 3, "cn=admin,dc=example,dc=com", "secret")
	mock := newMockConn()
	mock.setReadData(append([]byte{0x30, 0x86, 0, 0, 0, 0, 0, message[1]}, message[2:]...))
	msg := testutil.Must(NewConnection(mock, nil).ReadMessage())(t)
	testutil.Equal(t, "message ID", msg.MessageID, 7)
}

// FuzzReadMessage gives the bytes of a client to all code that decodes them. No
// input may cause a panic.
func FuzzReadMessage(f *testing.F) {
	for _, message := range wrongLengths {
		f.Add(message)
	}
	f.Add(createBindRequestMessage(1, 3, "cn=admin,dc=example,dc=com", "secret"))
	f.Add(createUnbindRequestMessage(2))
	f.Add([]byte("\x30\x26\x02\x01\x02\x63\x21\x04\x00\x0a\x01\x02\x0a\x01\x00\x02\x01\x00\x02\x01\x00\x01\x01\x00\xa2\x0a\xa3\x08\x04\x02cn\x04\x02d1\x30\x00"))
	f.Add([]byte("\x30\x1a\x02\x01\x03\x4a\x04cn=x\xa0\x0f\x30\x0d\x04\x071.2.3.4\x01\x01\xff\x04\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		mock := newMockConn()
		mock.setReadData(data)
		msg, err := NewConnection(mock, nil).ReadMessage()
		if err != nil {
			return
		}
		for _, control := range msg.Controls {
			control.OID = PersistentSearchOID
			checkDecoder(t, ParsePersistentSearchControl)(control)
		}
		for _, decode := range []func([]byte){
			checkDecoder(t, ldap.ParseBindRequest),
			checkDecoder(t, ldap.ParseSearchRequest),
			checkDecoder(t, ldap.ParseAddRequest),
			checkDecoder(t, ldap.ParseDeleteRequest),
			checkDecoder(t, ldap.ParseModifyRequest),
			checkDecoder(t, ldap.ParseModifyDNRequest),
			checkDecoder(t, ldap.ParseCompareRequest),
			checkDecoder(t, ldap.ParseAbandonRequest),
			checkDecoder(t, ParseExtendedRequest),
			checkDecoder(t, ParsePasswordModifyRequest),
		} {
			decode(msg.Operation.Data)
		}
	})
}

// checkDecoder returns a function that decodes one input. The decoder must give
// a request or an error.
func checkDecoder[In, Request any](t *testing.T, decode func(In) (*Request, error)) func(In) {
	return func(data In) {
		if request, err := decode(data); err == nil && request == nil {
			t.Error("the decoder gives no request and no error")
		}
	}
}
