package rest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// errInvalidValue is returned for a JSON value that is not an attribute value.
var errInvalidValue = errors.New(`a value must be a string or {"base64": "..."}`)

// Value is an attribute value. JSON holds only text, so a value that is not valid
// UTF-8, such as a photo or a certificate, travels as {"base64": "..."}. Both forms
// are good in a request.
type Value string

// binaryValue is the JSON form of a value that is no text.
type binaryValue struct {
	Base64 *string `json:"base64"`
}

// MarshalJSON implements json.Marshaler.
func (v Value) MarshalJSON() ([]byte, error) {
	if utf8.ValidString(string(v)) {
		return json.Marshal(string(v))
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(v))
	return json.Marshal(binaryValue{Base64: &encoded})
}

// UnmarshalJSON implements json.Unmarshaler. It refuses bytes that are not UTF-8,
// because the decoder would replace them without an error.
func (v *Value) UnmarshalJSON(data []byte) error {
	if !utf8.Valid(data) {
		return errInvalidValue
	}
	if data[0] == '"' {
		return json.Unmarshal(data, (*string)(v))
	}
	var binary binaryValue
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&binary); err != nil || binary.Base64 == nil {
		return errInvalidValue
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(*binary.Base64)
	if err != nil {
		return errInvalidValue
	}
	*v = Value(decoded)
	return nil
}

func toValues(texts []string) []Value {
	values := make([]Value, len(texts))
	for i, text := range texts {
		values[i] = Value(text)
	}
	return values
}

func toTexts(values []Value) []string {
	texts := make([]string, len(values))
	for i, value := range values {
		texts[i] = string(value)
	}
	return texts
}

// attributeTexts converts the attributes of a request for the backend.
func attributeTexts(attributes map[string][]Value) map[string][]string {
	converted := make(map[string][]string, len(attributes))
	for name, values := range attributes {
		converted[name] = toTexts(values)
	}
	return converted
}
