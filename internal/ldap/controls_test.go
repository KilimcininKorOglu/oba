package ldap

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// unbindWithControls returns an unbind message with the given bytes after the
// operation.
func unbindWithControls(controls ...byte) []byte {
	message := []byte{0x02, 0x01, 0x01, 0x42, 0x00}
	message = append(message, controls...)
	return append([]byte{0x30, byte(len(message))}, message...)
}

// The LDAP module of RFC 4511 uses implicit tags, so the tag [0] replaces the
// tag of the SEQUENCE OF. The controls follow it directly.
var (
	twoControls = []byte{
		0xA0, 0x11,
		0x30, 0x08, 0x04, 0x03, '1', '.', '2', 0x01, 0x01, 0xFF,
		0x30, 0x05, 0x04, 0x03, '1', '.', '3',
	}
	twoControlValues = []Control{{OID: "1.2", Criticality: true}, {OID: "1.3"}}
)

func TestControlsAreEncodedWithImplicitTag(t *testing.T) {
	message := &LDAPMessage{
		MessageID: 1,
		Operation: &RawOperation{Tag: ApplicationUnbindRequest},
		Controls:  twoControlValues,
	}
	got := testutil.Must(message.Encode())(t)
	if want := unbindWithControls(twoControls...); !bytes.Equal(got, want) {
		t.Errorf("Encode() = % X, want % X", got, want)
	}
}

func TestControlsWithImplicitTagAreParsed(t *testing.T) {
	message := testutil.Must(ParseLDAPMessage(unbindWithControls(twoControls...)))(t)
	if !reflect.DeepEqual(message.Controls, twoControlValues) {
		t.Errorf("Controls = %+v, want %+v", message.Controls, twoControlValues)
	}
}
