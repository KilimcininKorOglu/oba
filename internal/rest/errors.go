package rest

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// backendErrors maps backend errors to HTTP status, error code and message. An
// empty message stands for the text of the error itself.
var backendErrors = []struct {
	err     error
	status  int
	code    string
	message string
}{
	{backend.ErrInsufficientAccess, http.StatusForbidden, "insufficient_access", "insufficient access rights"},
	{backend.ErrReadOnlyEntry, http.StatusForbidden, "read_only_entry", ""},
	{backend.ErrTimeLimitExceeded, http.StatusGatewayTimeout, "time_limit_exceeded", "search time limit exceeded"},
	{backend.ErrPasswordRefused, http.StatusBadRequest, "password_refused", ""},
	{replica.ErrUnknown, http.StatusServiceUnavailable, "result_unknown", "the result is not known, the change can still take effect"},
	{replica.ErrUnavailable, http.StatusServiceUnavailable, "unavailable", "no server takes changes now, nothing was changed"},
	{replica.ErrMemberRefused, http.StatusConflict, "member_refused", ""},
	{backend.ErrNoParent, http.StatusNotFound, "parent_not_found", "the parent entry does not exist"},
	{backend.ErrNewSuperiorNotFound, http.StatusNotFound, "new_superior_not_found", "the new superior does not exist"},
	{backend.ErrBelowItself, http.StatusBadRequest, "below_itself", ""},
	{backend.ErrLinkRequired, http.StatusConflict, "link_required", ""},
	{backend.ErrAliasParent, http.StatusConflict, "parent_is_alias", "an alias has no entries below it"},
	{backend.ErrUndefinedAttribute, http.StatusBadRequest, "undefined_attribute_type", ""},
	{backend.ErrNoSuchAttribute, http.StatusBadRequest, "no_such_attribute", ""},
	{backend.ErrValueExists, http.StatusConflict, "value_exists", ""},
	{backend.ErrNoEqualityRule, http.StatusBadRequest, "inappropriate_matching", ""},
	{backend.ErrInvalidValue, http.StatusBadRequest, "invalid_attribute_syntax", ""},
	{backend.ErrReadOnlyAttribute, http.StatusBadRequest, "read_only_attribute", ""},
	{backend.ErrStructuralClass, http.StatusBadRequest, "object_class_mods_prohibited", ""},
	{schema.ErrInUse, http.StatusConflict, "definition_in_use", ""},
	{schema.ErrNoOwnDefinition, http.StatusNotFound, "definition_not_found", ""},
	{schema.ErrDefinition, http.StatusBadRequest, "invalid_definition", ""},
	{schema.ErrObjectClass, http.StatusBadRequest, "object_class_violation", ""},
	{schema.ErrSyntax, http.StatusBadRequest, "invalid_attribute_syntax", ""},
	{schema.ErrSingleValue, http.StatusBadRequest, "single_value", ""},
	{backend.ErrNotAllowedOnRDN, http.StatusBadRequest, "not_allowed_on_rdn", ""},
	{engine.ErrUIDNotUnique, http.StatusConflict, "uid_not_unique", "uid attribute value must be unique"},
	{engine.ErrEntryTooLarge, http.StatusRequestEntityTooLarge, "entry_too_large", ""},
	{backend.ErrInvalidPlacement, http.StatusBadRequest, "invalid_placement", "entry must be under the correct OU"},
	{backend.ErrInvalidCredentials, http.StatusUnauthorized, "invalid_credentials", "invalid credentials"},
	{backend.ErrEntryNotFound, http.StatusNotFound, "not_found", "entry not found"},
	{backend.ErrEntryExists, http.StatusConflict, "entry_exists", "entry already exists"},
	{backend.ErrInvalidDN, http.StatusBadRequest, "invalid_dn", "invalid DN"},
	{backend.ErrInvalidEntry, http.StatusBadRequest, "invalid_entry", "invalid entry"},
	{backend.ErrAccountDisabled, http.StatusUnauthorized, "account_disabled", "account is disabled"},
	{backend.ErrAccountLocked, http.StatusUnauthorized, "account_locked", "account is locked"},
	{backend.ErrPasswordExpired, http.StatusUnauthorized, "password_expired", "the password has expired"},
	{backend.ErrStorageError, http.StatusInternalServerError, "storage_error", "storage error"},
	{backend.ErrNotAllowedOnNonLeaf, http.StatusConflict, "not_allowed_on_non_leaf", "operation not allowed on non-leaf entry"},
}

// mapBackendError maps a backend error to HTTP status and error code.
func mapBackendError(err error) (int, string, string) {
	for _, m := range backendErrors {
		if errors.Is(err, m.err) {
			return m.status, m.code, cmp.Or(m.message, err.Error())
		}
	}
	return http.StatusInternalServerError, "internal_error", err.Error()
}

// writeJSON writes a JSON response. The data is encoded before the header is
// sent, so data that has no JSON form gets status 500 and not a cut off body.
func writeJSON(w http.ResponseWriter, status int, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(append(body, '\n')); err != nil {
		// The client is gone, so no other answer can reach it.
		// loggingResponseWriter keeps the error and LoggingMiddleware logs it.
		return
	}
}

// bearerChallenge tells a client how to log in (RFC 6750, 3). Basic is not in it,
// because a browser then shows its own login window over the panel.
const bearerChallenge = `Bearer realm="oba"`

// writeError answers with an error. Each 401 needs a challenge (RFC 9110, 15.5.2).
func writeError(w http.ResponseWriter, status int, code, message string) {
	if status == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") == "" {
		w.Header().Set("WWW-Authenticate", bearerChallenge)
	}
	writeJSON(w, status, ErrorResponse{
		Error:   code,
		Code:    status,
		Message: message,
	})
}
