package backend

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The codes come from RFC 4511: appendix A, and 4.7 for a missing parent.
func TestLDAPResult(t *testing.T) {
	for err, want := range map[error]ldap.ResultCode{
		backendError(replica.NotFound):    32,
		backendError(replica.Exists):      68,
		backendError(replica.NoParent):    32,
		backendError(replica.HasChildren): 66,
		backendError(replica.UIDTaken):    19,
		backendError(replica.TooLarge):    11,
		backendError(replica.InvalidDN):   34,
		backendError(replica.BelowItself): 53,
		ErrInvalidPlacement:               64,
		replica.ErrUnavailable:            52,
		replica.ErrUnknown:                52,
		ErrInsufficientAccess:             50,
		errors.New("disk failure"):        80,
	} {
		code, message := LDAPResult(fmt.Errorf("change: %w", err))
		testutil.Equal(t, err.Error(), code, want)
		if message == "" {
			t.Errorf("%v has no message", err)
		}
	}
	code, _ := LDAPResult(nil)
	testutil.Equal(t, "no error", code, ldap.ResultSuccess)
}

// Another server knows an error only as the first of the list that matches. When a
// wide error comes before a narrow one, the client gets another result there.
func TestErrorsKeepTheirResultBetweenServers(t *testing.T) {
	known := newDirectory(t).service().Errors
	for i, err := range known {
		for _, wider := range known[:i] {
			if errors.Is(err, wider) {
				t.Errorf("%q comes after %q, which hides it", err, wider)
			}
		}
	}
	for _, result := range ldapResults {
		if !slices.Contains(known, result.err) {
			t.Errorf("another server cannot tell %q from an internal error", result.err)
		}
	}
}

// A refusal comes from the request. The client must not see it as a failure of
// the server.
func TestEveryRefusalHasAResult(t *testing.T) {
	for refusal := replica.Accepted + 1; refusal.Known(); refusal++ {
		if code, _ := LDAPResult(backendError(refusal)); code == ldap.ResultOther {
			t.Errorf("%q gives the result of an internal error", refusal.Error())
		}
	}
}
