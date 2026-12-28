package rest

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/raft"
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
	{backend.ErrTimeLimitExceeded, http.StatusRequestTimeout, "time_limit_exceeded", "search time limit exceeded"},
	{backend.ErrPasswordRefused, http.StatusBadRequest, "password_refused", ""},
	{raft.ErrNotLeader, http.StatusServiceUnavailable, "not_leader", "write operations must be sent to the leader"},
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
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "uid attribute") && strings.Contains(text, "unique") {
		return http.StatusConflict, "uid_not_unique", "uid attribute value must be unique"
	}
	return http.StatusInternalServerError, "internal_error", err.Error()
}

// ldapResultCodeFromError returns LDAP result code from backend error.
func ldapResultCodeFromError(err error) int {
	switch {
	case errors.Is(err, backend.ErrInsufficientAccess):
		return int(ldap.ResultInsufficientAccessRights)
	case errors.Is(err, backend.ErrPasswordRefused):
		return int(ldap.ResultConstraintViolation)
	case errors.Is(err, backend.ErrInvalidCredentials):
		return int(ldap.ResultInvalidCredentials)
	case errors.Is(err, backend.ErrEntryNotFound):
		return int(ldap.ResultNoSuchObject)
	case errors.Is(err, backend.ErrEntryExists):
		return int(ldap.ResultEntryAlreadyExists)
	case errors.Is(err, backend.ErrInvalidDN):
		return int(ldap.ResultInvalidDNSyntax)
	case errors.Is(err, backend.ErrNotAllowedOnNonLeaf):
		return int(ldap.ResultNotAllowedOnNonLeaf)
	case errors.Is(err, engine.ErrEntryTooLarge):
		return int(ldap.ResultAdminLimitExceeded)
	default:
		return int(ldap.ResultOther)
	}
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

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorResponse{
		Error:   code,
		Code:    status,
		Message: message,
	})
}
