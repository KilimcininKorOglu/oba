package ldap

import (
	"errors"
	"runtime"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// nestedSearch returns a search request whose filter is a presence filter for
// attribute inside the given number of NOT filters.
func nestedSearch(depth int, attribute []byte) []byte {
	filter := bertest.NewEncoder(64)
	filter.WriteTaggedValue(FilterTagPresent, false, attribute)
	for range depth {
		outer := bertest.NewEncoder(64)
		outer.WriteTaggedValue(FilterTagNot, true, filter.Bytes())
		filter = outer
	}

	request := bertest.NewEncoder(256)
	request.WriteOctetString([]byte("dc=example,dc=com"))
	request.WriteEnumerated(2)
	request.WriteEnumerated(0)
	request.WriteInteger(0)
	request.WriteInteger(0)
	request.WriteBoolean(false)
	request.WriteRaw(filter.Bytes())
	request.EndSequence(request.BeginSequence())
	return request.Bytes()
}

// TestDeeplyNestedFilterIsRefused sends the filter of an attack: each level
// costs a few bytes, but the server needs stack and memory for all of them.
func TestDeeplyNestedFilterIsRefused(t *testing.T) {
	_, err := ParseSearchRequest(nestedSearch(2000, []byte("cn")))
	if !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("error = %v, want ErrInvalidFilter", err)
	}
}

func TestNestedFilterIsAccepted(t *testing.T) {
	request := testutil.Must(ParseSearchRequest(nestedSearch(20, []byte("cn"))))(t)

	filter := request.Filter
	for filter.Child != nil {
		filter = filter.Child
	}
	testutil.Equal(t, "innermost attribute", filter.Attribute, "cn")
}

// TestNestedFilterIsNotCopiedPerLevel measures the memory for a large value in
// a nested filter. A copy for each level needs 50 times the size of the value.
func TestNestedFilterIsNotCopiedPerLevel(t *testing.T) {
	const valueSize = 1 << 20
	request := nestedSearch(50, make([]byte, valueSize))

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	testutil.Must(ParseSearchRequest(request))(t)
	runtime.ReadMemStats(&after)

	if used := after.TotalAlloc - before.TotalAlloc; used > 5*valueSize {
		t.Errorf("the parser allocated %d bytes for a filter of %d bytes", used, valueSize)
	}
}
