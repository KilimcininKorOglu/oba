package server

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 3062, 2: SEQUENCE { [0] userIdentity, [1] oldPasswd, [2] newPasswd }, each
// of them optional.
func TestParsePasswordModifyRequest(t *testing.T) {
	for _, tt := range []struct {
		name          string
		value         []byte
		user, old, to []byte
	}{
		{name: "no value"},
		{name: "all fields", value: []byte("\x30\x0b\x80\x03u=a\x81\x01o\x82\x01n"), user: []byte("u=a"), old: []byte("o"), to: []byte("n")},
		{name: "only the new password", value: []byte("\x30\x03\x82\x01n"), to: []byte("n")},
		{name: "an empty old password was sent", value: []byte("\x30\x02\x81\x00"), old: []byte{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := testutil.Must(ParsePasswordModifyRequest(tt.value))(t)
			for name, field := range map[string][2][]byte{
				"user": {req.UserIdentity, tt.user}, "old": {req.OldPassword, tt.old}, "new": {req.NewPassword, tt.to},
			} {
				got, want := field[0], field[1]
				if string(got) != string(want) || (got == nil) != (want == nil) {
					t.Errorf("%s = %#v, want %#v", name, got, want)
				}
			}
		})
	}
}

func TestParsePasswordModifyRequestRefusesOtherData(t *testing.T) {
	for name, value := range map[string]string{
		"empty":                "",
		"no sequence":          "\x04\x01n",
		"cut sequence":         "\x30\x09\x82\x01n",
		"cut field":            "\x30\x03\x82\x05n",
		"cut tag":              "\x30\x06\x81\x03old\x9f",
		"unknown field":        "\x30\x06\x82\x01n\x83\x01x",
		"field of other class": "\x30\x03\x04\x01n",
		"constructed field":    "\x30\x05\xa2\x03\x04\x01n",
		"two new passwords":    "\x30\x06\x82\x01n\x82\x01m",
		"wrong order":          "\x30\x06\x82\x01n\x81\x01o",
		"data after the end":   "\x30\x03\x82\x01n\x00",
	} {
		if req, err := ParsePasswordModifyRequest([]byte(value)); err == nil {
			t.Errorf("%s: request = %+v, want an error", name, req)
		}
	}
}

// RFC 3062, 2: SEQUENCE { [0] genPasswd }.
func TestEncodeGeneratedPassword(t *testing.T) {
	testutil.Equal(t, "value", string(testutil.Must(EncodeGeneratedPassword("abc"))(t)), "\x30\x05\x80\x03abc")
}
