package filter

import (
	"errors"
	"strings"
	"testing"
)

func nestedFilter(depth int) string {
	return strings.Repeat("(!", depth) + "(cn=alice)" + strings.Repeat(")", depth)
}

// TestParseRefusesDeepNesting parses the filter of an attack that uses the
// stack of the server.
func TestParseRefusesDeepNesting(t *testing.T) {
	if _, err := Parse(nestedFilter(2000)); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("NOT filters: error = %v, want ErrInvalidFilter", err)
	}
	list := strings.Repeat("(&", 2000) + "(cn=alice)" + strings.Repeat(")", 2000)
	if _, err := Parse(list); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("AND filters: error = %v, want ErrInvalidFilter", err)
	}
}

func TestParseAcceptsNesting(t *testing.T) {
	if _, err := Parse(nestedFilter(20)); err != nil {
		t.Errorf("error = %v", err)
	}
}
