package backend

import (
	"cmp"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// ldapResults maps errors to the result codes of RFC 4511, appendix A. An empty
// message stands for the text of the error itself. The first match counts.
var ldapResults = []struct {
	err     error
	code    ldap.ResultCode
	message string
}{
	{ErrInsufficientAccess, ldap.ResultInsufficientAccessRights, "insufficient access rights"},
	{ErrMayNotActAs, ldap.ResultAuthorizationDenied, "the user may not work in the name of the other one"},
	{ErrInvalidCredentials, ldap.ResultInvalidCredentials, "invalid credentials"},
	{ErrPasswordExpired, ldap.ResultInvalidCredentials, "the password has expired"},
	{ErrEntryExists, ldap.ResultEntryAlreadyExists, "entry already exists"},
	{ErrNoParent, ldap.ResultNoSuchObject, "the parent entry does not exist"},
	{ErrNewSuperiorNotFound, ldap.ResultNoSuchObject, "the new superior does not exist"},
	{ErrEntryNotFound, ldap.ResultNoSuchObject, "entry not found"},
	{ErrAliasTarget, ldap.ResultAliasProblem, "the alias names no entry"},
	{ErrAliasParent, ldap.ResultAliasProblem, "an alias has no entries below it"},
	{ErrAliasAccess, ldap.ResultAliasDereferencingProblem, "the alias cannot be followed"},
	{ErrAliasLoop, ldap.ResultLoopDetect, "the aliases do not end"},
	{ErrReferral, ldap.ResultReferral, "another server holds the entry"},
	{ErrMultipleServers, ldap.ResultAffectsMultipleDSAs, "another server holds a part of the tree"},
	{ErrNotAllowedOnNonLeaf, ldap.ResultNotAllowedOnNonLeaf, "entry has children"},
	{ErrSizeLimitExceeded, ldap.ResultSizeLimitExceeded, "size limit exceeded"},
	{ErrTimeLimitExceeded, ldap.ResultTimeLimitExceeded, "time limit exceeded"},
	{ErrUndefinedAttribute, ldap.ResultUndefinedAttributeType, ""},
	{ErrNoSuchAttribute, ldap.ResultNoSuchAttribute, ""},
	{ErrValueExists, ldap.ResultAttributeOrValueExists, ""},
	{ErrNoEqualityRule, ldap.ResultInappropriateMatching, ""},
	{ErrInvalidValue, ldap.ResultInvalidAttributeSyntax, ""},
	{ErrStructuralClass, ldap.ResultObjectClassModsProhibited, ""},
	{schema.ErrObjectClass, ldap.ResultObjectClassViolation, ""},
	{schema.ErrSyntax, ldap.ResultInvalidAttributeSyntax, ""},
	{schema.ErrSingleValue, ldap.ResultConstraintViolation, ""},
	{ErrNotAllowedOnRDN, ldap.ResultNotAllowedOnRDN, ""},
	{ErrReadOnlyAttribute, ldap.ResultConstraintViolation, ""},
	{ErrPasswordRefused, ldap.ResultConstraintViolation, ""},
	{engine.ErrUIDNotUnique, ldap.ResultConstraintViolation, "the uid belongs to another user"},
	{engine.ErrEntryTooLarge, ldap.ResultAdminLimitExceeded, ""},
	{replica.ErrReplyTooLarge, ldap.ResultAdminLimitExceeded, "the copy of the entry is too large"},
	{ErrAssertionFailed, ldap.ResultAssertionFailed, "the assertion is not true"},
	{ErrNotIncrementable, ldap.ResultConstraintViolation, ""},
	{ErrInvalidPlacement, ldap.ResultNamingViolation, ""},
	{ErrInvalidDN, ldap.ResultInvalidDNSyntax, "invalid DN"},
	{ErrInvalidEntry, ldap.ResultInvalidDNSyntax, "the entry has no DN"},
	{ErrAccountLocked, ldap.ResultUnwillingToPerform, "the account is locked"},
	{ErrBelowItself, ldap.ResultUnwillingToPerform, ""},
	{ErrLinkRequired, ldap.ResultUnwillingToPerform, ""},
	{ErrReadOnlyEntry, ldap.ResultUnwillingToPerform, ""},
	{ErrNoSyncBase, ldap.ResultUnwillingToPerform, "the entry has no entryUUID"},
	{ErrRefreshRequired, ldap.ResultSyncRefreshRequired, "the server cannot tell what changed"},
	{ErrBehind, ldap.ResultBusy, "the server does not have the latest changes yet"},
	{replica.ErrUnknown, ldap.ResultUnavailable, "the result is not known, the change can still take effect"},
	{replica.ErrUnavailable, ldap.ResultUnavailable, "no server takes changes now, nothing was changed"},
}

// LDAPResult returns the LDAP result code and the message for an error of this
// package. An unknown error is an internal one.
func LDAPResult(err error) (ldap.ResultCode, string) {
	if err == nil {
		return ldap.ResultSuccess, ""
	}
	for _, m := range ldapResults {
		if errors.Is(err, m.err) {
			return m.code, cmp.Or(m.message, err.Error())
		}
	}
	return ldap.ResultOther, err.Error()
}
