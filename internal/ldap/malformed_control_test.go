package ldap

import (
	"bytes"
	"testing"
)

// TestMalformedControlIsRefused damages the second control. The server must not
// run the operation without a control that the client sent.
func TestMalformedControlIsRefused(t *testing.T) {
	damaged := bytes.Clone(twoControls)
	damaged[len(damaged)-5] = 0x02
	if message, err := ParseLDAPMessage(unbindWithControls(damaged...)); err == nil {
		t.Errorf("Controls = %+v, want an error", message.Controls)
	}
}
