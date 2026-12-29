package rest

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
)

const (
	// maxBodySize lets the largest entry (engine.MaxEntrySize, 64 MB) through in
	// its Base64 form, which is a third larger.
	maxBodySize = 96 << 20

	// maxLoginSize is for a request that anybody can send.
	maxLoginSize = 64 << 10
)

// readBody reads the JSON value of a request into target. On failure it answers
// the request and returns false.
//
// It refuses what encoding/json changes without an error: bytes that are not
// UTF-8, half of a surrogate pair, a second member with the same name and data
// after the value (RFC 8259, 2, 4 and 8).
func readBody(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	err := jsonv2.UnmarshalRead(http.MaxBytesReader(w, r.Body, limit), target,
		json.DefaultOptionsV1(), jsontext.AllowInvalidUTF8(false), jsontext.AllowDuplicateNames(false))
	if err == nil {
		return true
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", fmt.Sprintf("the body is larger than %d bytes", limit))
		return false
	}
	writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
	return false
}
