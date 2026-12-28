package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// Handlers contains all REST API handlers.
type Handlers struct {
	backend       *backend.ObaBackend
	auth          *Authenticator
	aclManager    *acl.Manager
	configManager *config.ConfigManager
	logger        logging.Logger
	startTime     time.Time
	requestCount  int64
	activeConns   int64

	// Cluster backend (nil if not in cluster mode)
	clusterBackend *raft.ClusterBackend

	// Operation counters
	bindCount    int64
	searchCount  int64
	addCount     int64
	modifyCount  int64
	deleteCount  int64
	compareCount int64

	// Failed login counter (last 24h tracking)
	failedLogins24h int64

	// Shared secret for internal cluster endpoints
	internalSecret string

	// Buffered audit log channel
	auditCh   chan auditEntry
	auditDone chan struct{}
}

type auditEntry struct {
	logger logging.Logger
	msg    string
	fields []interface{}
}

// NewHandlers creates new handlers.
func NewHandlers(be *backend.ObaBackend, auth *Authenticator, internalSecret string) *Handlers {
	h := &Handlers{
		backend:        be,
		auth:           auth,
		internalSecret: internalSecret,
		startTime:      time.Now(),
		auditCh:        make(chan auditEntry, 1024),
		auditDone:      make(chan struct{}),
	}
	go h.auditWorker()
	return h
}

// SetACLManager sets the ACL manager for ACL-related endpoints.
func (h *Handlers) SetACLManager(m *acl.Manager) {
	h.aclManager = m
}

// SetConfigManager sets the config manager for config-related endpoints.
func (h *Handlers) SetConfigManager(m *config.ConfigManager) {
	h.configManager = m
}

// SetClusterBackend sets the cluster backend for cluster mode.
func (h *Handlers) SetClusterBackend(cb *raft.ClusterBackend) {
	h.clusterBackend = cb
}

// IncrementConnections increments active connection count.
func (h *Handlers) IncrementConnections() {
	atomic.AddInt64(&h.activeConns, 1)
}

// DecrementConnections decrements active connection count.
func (h *Handlers) DecrementConnections() {
	atomic.AddInt64(&h.activeConns, -1)
}

func (h *Handlers) auditWorker() {
	defer close(h.auditDone)
	for entry := range h.auditCh {
		entry.logger.Info(entry.msg, entry.fields...)
	}
}

// StopAudit drains and stops the audit log worker.
func (h *Handlers) StopAudit() {
	close(h.auditCh)
	<-h.auditDone
}

// auditLog logs an audit message with user context and client IP
func (h *Handlers) auditLog(r *http.Request, msg string, keyvals ...interface{}) {
	h.auditLogWithUser(r, "", msg, keyvals...)
}

// auditLogWithUser logs an audit message with explicit user (for login)
func (h *Handlers) auditLogWithUser(r *http.Request, user string, msg string, keyvals ...interface{}) {
	if h.logger == nil {
		return
	}
	logger := h.logger.WithSource("rest")
	// Use explicit user if provided, otherwise get from context
	if user == "" {
		user = BindDN(r)
	}
	if user != "" {
		logger = logger.WithUser(user)
	}
	// Add client IP
	keyvals = append(keyvals, "remoteAddr", getClientIPFromRequest(r))

	fields := append([]interface{}(nil), keyvals...)
	select {
	case h.auditCh <- auditEntry{logger: logger, msg: msg, fields: fields}:
	default:
	}
}

// getClientIPFromRequest extracts client IP from request
func getClientIPFromRequest(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return xri
	}
	return r.RemoteAddr
}

// HandleBind handles POST /api/v1/auth/bind
func (h *Handlers) HandleBind(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.bindCount, 1)

	var req BindRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	token, err := h.auth.Authenticate(req.DN, req.Password)
	if err != nil {
		atomic.AddInt64(&h.failedLogins24h, 1)
		if errors.Is(err, backend.ErrInvalidCredentials) {
			h.auditLogWithUser(r, req.DN, "login failed: invalid credentials")
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid DN or password")
			return
		}
		if errors.Is(err, backend.ErrAccountLocked) {
			h.auditLogWithUser(r, req.DN, "login failed: account locked")
			writeError(w, http.StatusUnauthorized, "account_locked", "account is locked due to too many failed attempts")
			return
		}
		h.auditLogWithUser(r, req.DN, "login failed: "+err.Error())
		writeError(w, http.StatusInternalServerError, "auth_error", err.Error())
		return
	}

	h.auditLogWithUser(r, req.DN, "login successful")

	http.SetCookie(w, &http.Cookie{
		Name:     "oba_token",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   true,
		MaxAge:   int(h.auth.GetTokenTTL().Seconds()),
	})

	writeJSON(w, http.StatusOK, BindResponse{
		Success: true,
		Token:   token,
	})
}

// HandleLogout handles POST /api/v1/auth/logout
func (h *Handlers) HandleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     "oba_token",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// HandleGetEntry handles GET /api/v1/entries/{dn}
func (h *Handlers) HandleGetEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	entries, err := h.backend.Search(decodedDN, int(ldap.ScopeBaseObject), nil)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	if len(entries) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}

	h.auditLog(r, "get entry", "dn", decodedDN)
	writeJSON(w, http.StatusOK, convertEntry(entries[0]))
}

// HandleSearch handles GET /api/v1/search
func (h *Handlers) HandleSearch(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.searchCount, 1)

	query := newQueryReader(r)
	target := query.searchTarget()
	offset := query.count("offset", 0)
	limit := query.count("limit", 0)
	timeLimit := query.count("timeLimit", 0)
	attributes := query.list("attributes")
	if query.failed(w) {
		return
	}

	entries, err := h.searchWithin(r.Context(), time.Duration(timeLimit)*time.Second, target)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	start := min(offset, len(entries))
	end := len(entries)
	if limit > 0 {
		end = min(start+limit, end)
	}
	result := make([]*Entry, 0, end-start)
	for _, e := range entries[start:end] {
		result = append(result, convertEntryWithAttrs(e, attributes))
	}

	h.auditLog(r, "search", "baseDN", target.baseDN,
		"scope", target.scopeName, "filter", target.filterText, "results", len(result))

	writeJSON(w, http.StatusOK, SearchResponse{
		Entries:    result,
		TotalCount: len(entries),
		Offset:     offset,
		Limit:      limit,
		HasMore:    end < len(entries),
	})
}

var errSearchTimeLimit = errors.New("search time limit exceeded")

// searchWithin runs the search and stops the wait when the client leaves or the
// time limit ends. Zero means no limit.
func (h *Handlers) searchWithin(ctx context.Context, limit time.Duration, target searchTarget) ([]*backend.Entry, error) {
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}

	type outcome struct {
		entries []*backend.Entry
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		entries, err := h.search(target)
		done <- outcome{entries, err}
	}()

	select {
	case <-ctx.Done():
		return nil, errSearchTimeLimit
	case result := <-done:
		return result.entries, result.err
	}
}

func (h *Handlers) search(target searchTarget) ([]*backend.Entry, error) {
	entries, err := h.backend.Search(target.baseDN, int(target.scope), target.filter)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 && target.scope == ldap.ScopeSingleLevel && target.filter == nil {
		return h.childrenFromSubtree(target.baseDN)
	}
	return entries, nil
}

// childrenFromSubtree finds the children of a base entry that is not stored, so
// that a listing shows them. When the children are not stored either, it
// returns a container for each one that has stored descendants.
func (h *Handlers) childrenFromSubtree(baseDN string) ([]*backend.Entry, error) {
	subtree, err := h.backend.Search(baseDN, int(ldap.ScopeWholeSubtree), nil)
	if err != nil {
		return nil, err
	}

	var children []*backend.Entry
	containers := make(map[string]*backend.Entry)
	for _, entry := range subtree {
		dn, err := childAbove(entry.DN, baseDN)
		if err != nil {
			return nil, err
		}
		if dn == entry.DN {
			children = append(children, entry)
		} else if dn != "" && containers[dn] == nil {
			containers[dn] = newContainer(dn)
		}
	}
	if len(children) > 0 {
		return children, nil
	}
	return slices.SortedFunc(maps.Values(containers), func(a, b *backend.Entry) int {
		return strings.Compare(a.DN, b.DN)
	}), nil
}

// childAbove returns the direct child of the base that holds the entry, or the
// entry itself when it is a direct child. The base itself gives "".
func childAbove(dn, baseDN string) (string, error) {
	for dn != "" {
		direct, err := radix.IsDirectChildOf(dn, baseDN)
		if err != nil || direct {
			return dn, err
		}
		if dn, err = radix.GetParentDN(dn); err != nil {
			return "", err
		}
	}
	return "", nil
}

func newContainer(dn string) *backend.Entry {
	entry := backend.NewEntry(dn)
	entry.SetAttribute("objectClass", "top", "organizationalUnit")
	rdn, _, _ := strings.Cut(dn, ",")
	if attribute, value, found := strings.Cut(rdn, "="); found {
		entry.SetAttribute(attribute, value)
	}
	return entry
}

// HandleAddEntry handles POST /api/v1/entries
func (h *Handlers) HandleAddEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.addCount, 1)

	var req AddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if req.DN == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	entry := &backend.Entry{
		DN:         req.DN,
		Attributes: req.Attributes,
	}

	bindDN := BindDN(r)
	err := h.backend.AddWithBindDN(entry, bindDN)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry added", "dn", req.DN)
	w.Header().Set("Location", "/api/v1/entries/"+url.PathEscape(req.DN))
	writeJSON(w, http.StatusCreated, convertEntry(entry))
}

var modificationTypes = map[string]backend.ModificationType{
	"add":     backend.ModAdd,
	"delete":  backend.ModDelete,
	"replace": backend.ModReplace,
}

// modifications converts the changes of a request. An unknown operation is an
// error.
func modifications(changes []ModifyChange) ([]backend.Modification, error) {
	converted := make([]backend.Modification, len(changes))
	for i, c := range changes {
		modType, known := modificationTypes[c.Operation]
		if !known {
			return nil, errors.New("operation must be add, delete, or replace")
		}
		converted[i] = backend.Modification{Type: modType, Attribute: c.Attribute, Values: c.Values}
	}
	return converted, nil
}

// HandleModifyEntry handles PUT/PATCH /api/v1/entries/{dn}
func (h *Handlers) HandleModifyEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.modifyCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	var req ModifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	changes, err := modifications(req.Changes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_operation", err.Error())
		return
	}

	bindDN := BindDN(r)
	err = h.backend.ModifyWithBindDN(decodedDN, changes, bindDN)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry modified", "dn", decodedDN, "changes", len(changes))

	entries, _ := h.backend.Search(decodedDN, int(ldap.ScopeBaseObject), nil)
	if len(entries) > 0 {
		writeJSON(w, http.StatusOK, convertEntry(entries[0]))
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleDeleteEntry handles DELETE /api/v1/entries/{dn}
func (h *Handlers) HandleDeleteEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.deleteCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	err = h.backend.Delete(decodedDN)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry deleted", "dn", decodedDN)
	w.WriteHeader(http.StatusNoContent)
}

// HandleDisableEntry handles POST /api/v1/entries/{dn}/disable
func (h *Handlers) HandleDisableEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	bindDN := BindDN(r)
	changes := []backend.Modification{
		{Type: backend.ModReplace, Attribute: "obaDisabled", Values: []string{"TRUE"}},
	}

	err = h.backend.ModifyWithBindDN(decodedDN, changes, bindDN)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "user disabled", "dn", decodedDN)
	writeJSON(w, http.StatusOK, map[string]interface{}{"success": true, "disabled": true})
}

// HandleEnableEntry handles POST /api/v1/entries/{dn}/enable
func (h *Handlers) HandleEnableEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	bindDN := BindDN(r)
	changes := []backend.Modification{
		{Type: backend.ModDelete, Attribute: "obaDisabled", Values: nil},
	}

	err = h.backend.ModifyWithBindDN(decodedDN, changes, bindDN)
	if err != nil {
		// Ignore "no such attribute" error when enabling
		if !errors.Is(err, backend.ErrEntryNotFound) {
			status, code, msg := mapBackendError(err)
			writeError(w, status, code, msg)
			return
		}
	}

	h.auditLog(r, "user enabled", "dn", decodedDN)
	writeJSON(w, http.StatusOK, map[string]interface{}{"success": true, "disabled": false})
}

// HandleUnlockEntry handles POST /api/v1/entries/{dn}/unlock
func (h *Handlers) HandleUnlockEntry(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	// Unlock the account in backend
	h.backend.UnlockAccount(decodedDN)

	h.auditLog(r, "account unlocked", "dn", decodedDN)
	writeJSON(w, http.StatusOK, map[string]interface{}{"success": true, "locked": false})
}

// HandleGetLockStatus handles GET /api/v1/entries/{dn}/lock-status
func (h *Handlers) HandleGetLockStatus(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	locked := h.backend.IsAccountLocked(decodedDN)

	writeJSON(w, http.StatusOK, map[string]interface{}{"dn": decodedDN, "locked": locked})
}

// HandleModifyDN handles POST /api/v1/entries/{dn}/move
func (h *Handlers) HandleModifyDN(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	decodedDN, err := url.PathUnescape(dn)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_dn", "invalid DN encoding")
		return
	}

	var req ModifyDNRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if req.NewRDN == "" {
		writeError(w, http.StatusBadRequest, "missing_new_rdn", "newRDN is required")
		return
	}

	// Use backend's ModifyDN which handles cluster mode atomically
	modifyReq := &backend.ModifyDNRequest{
		DN:           decodedDN,
		NewRDN:       req.NewRDN,
		DeleteOldRDN: req.DeleteOldRDN,
		NewSuperior:  req.NewSuperior,
	}

	if err := h.backend.ModifyDN(modifyReq); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	// Calculate new DN for response
	newDN := calculateNewDN(decodedDN, req.NewRDN, req.NewSuperior)

	h.auditLog(r, "entry moved", "oldDN", decodedDN, "newDN", newDN)

	// Fetch the moved entry for response
	entries, _ := h.backend.Search(newDN, int(ldap.ScopeBaseObject), nil)
	if len(entries) > 0 {
		w.Header().Set("Location", "/api/v1/entries/"+url.PathEscape(newDN))
		writeJSON(w, http.StatusOK, convertEntry(entries[0]))
	} else {
		w.Header().Set("Location", "/api/v1/entries/"+url.PathEscape(newDN))
		writeJSON(w, http.StatusOK, map[string]string{"dn": newDN})
	}
}

// HandleCompare handles POST /api/v1/compare
func (h *Handlers) HandleCompare(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	atomic.AddInt64(&h.compareCount, 1)

	var req CompareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	entries, err := h.backend.Search(req.DN, int(ldap.ScopeBaseObject), nil)
	if err != nil || len(entries) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "entry not found")
		return
	}

	entry := entries[0]
	values := entry.GetAttribute(req.Attribute)
	match := false
	for _, v := range values {
		if v == req.Value {
			match = true
			break
		}
	}

	h.auditLog(r, "compare", "dn", req.DN, "attribute", req.Attribute, "match", match)
	writeJSON(w, http.StatusOK, CompareResponse{Match: match})
}

// HandleHealth handles GET /api/v1/health
func (h *Handlers) HandleHealth(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(h.startTime)

	writeJSON(w, http.StatusOK, HealthResponse{
		Status:      "ok",
		Version:     "1.1.0",
		Uptime:      uptime.String(),
		UptimeSecs:  int64(uptime.Seconds()),
		StartTime:   h.startTime,
		Connections: int(atomic.LoadInt64(&h.activeConns)),
		Requests:    atomic.LoadInt64(&h.requestCount),
	})
}

// HandleStats handles GET /api/v1/stats
func (h *Handlers) HandleStats(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(h.startTime)

	// Get storage stats
	engineStats := h.backend.Stats()
	storageStats := StorageStats{}
	if engineStats != nil {
		storageStats = StorageStats{
			EntryCount:         engineStats.EntryCount,
			IndexCount:         engineStats.IndexCount,
			TotalPages:         engineStats.TotalPages,
			UsedPages:          engineStats.UsedPages,
			FreePages:          engineStats.FreePages,
			BufferPoolSize:     engineStats.BufferPoolSize,
			DirtyPages:         engineStats.DirtyPages,
			ActiveTransactions: engineStats.ActiveTransactions,
			WALSize:            engineStats.WALSize,
		}
	}

	// Get security stats
	securityStats := SecurityStats{
		LockedAccounts:   h.backend.GetLockedAccountCount(),
		DisabledAccounts: h.backend.GetDisabledAccountCount(),
		FailedLogins24h:  int(atomic.LoadInt64(&h.failedLogins24h)),
	}

	// Get system stats
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	systemStats := SystemStats{
		GoRoutines:  runtime.NumGoroutine(),
		MemoryAlloc: memStats.Alloc,
		MemoryTotal: memStats.TotalAlloc,
		MemorySys:   memStats.Sys,
		NumGC:       memStats.NumGC,
		NumCPU:      runtime.NumCPU(),
	}

	// Get operation stats
	operationStats := OperationStats{
		Binds:    atomic.LoadInt64(&h.bindCount),
		Searches: atomic.LoadInt64(&h.searchCount),
		Adds:     atomic.LoadInt64(&h.addCount),
		Modifies: atomic.LoadInt64(&h.modifyCount),
		Deletes:  atomic.LoadInt64(&h.deleteCount),
		Compares: atomic.LoadInt64(&h.compareCount),
	}

	// Get timezone
	zone, _ := time.Now().Zone()

	writeJSON(w, http.StatusOK, StatsResponse{
		Status:      "ok",
		Version:     "1.1.0",
		Uptime:      uptime.String(),
		UptimeSecs:  int64(uptime.Seconds()),
		StartTime:   h.startTime,
		Connections: int(atomic.LoadInt64(&h.activeConns)),
		Requests:    atomic.LoadInt64(&h.requestCount),
		Timezone:    zone,
		Storage:     storageStats,
		Security:    securityStats,
		System:      systemStats,
		Operations:  operationStats,
	})
}

// HandleActivities handles GET /api/v1/activities
func (h *Handlers) HandleActivities(w http.ResponseWriter, r *http.Request) {
	// Get limit from query params
	limitStr := r.URL.Query().Get("limit")
	limit := 10
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 100 {
			limit = l
		}
	}

	// Get activities from log store
	activities := []ActivityEntry{}
	store := h.getLogStore()
	if store != nil {
		logs, _, _ := store.Query(logging.QueryOptions{
			Limit: limit,
		})
		for _, log := range logs {
			activities = append(activities, ActivityEntry{
				Timestamp: log.Timestamp,
				Type:      log.Level,
				User:      log.User,
				Message:   log.Message,
				Source:    log.Source,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"activities": activities,
		"count":      len(activities),
	})
}

// HandleBulk handles POST /api/v1/bulk
func (h *Handlers) HandleBulk(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	var req BulkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if len(req.Operations) == 0 {
		writeError(w, http.StatusBadRequest, "empty_operations", "at least one operation is required")
		return
	}

	results, succeeded, failed := h.runBulk(req, BindDN(r))

	status := http.StatusOK
	if failed > 0 && succeeded == 0 {
		status = http.StatusBadRequest
	} else if failed > 0 {
		status = http.StatusMultiStatus
	}

	h.auditLog(r, "bulk operation", "total", len(req.Operations), "succeeded", succeeded, "failed", failed)

	writeJSON(w, status, BulkResponse{
		Success:    failed == 0,
		TotalCount: len(req.Operations),
		Succeeded:  succeeded,
		Failed:     failed,
		Results:    results,
	})
}

// runBulk runs the operations in order and counts the ones that succeeded and
// failed. After an error with stopOnError it skips the rest, which counts as
// neither.
func (h *Handlers) runBulk(req BulkRequest, bindDN string) (results []BulkOperationResult, succeeded, failed int) {
	results = make([]BulkOperationResult, len(req.Operations))
	for i, op := range req.Operations {
		result := &results[i]
		*result = BulkOperationResult{Index: i, DN: op.DN, Operation: op.Operation}

		if req.StopOnError && failed > 0 {
			result.Error = "skipped due to previous error"
			continue
		}
		if err := h.runBulkOperation(op, bindDN); err != nil {
			result.Error = err.Error()
			result.ResultCode = ldapResultCodeFromError(err)
			failed++
			continue
		}
		result.Success = true
		succeeded++
	}
	return results, succeeded, failed
}

func (h *Handlers) runBulkOperation(op BulkOperation, bindDN string) error {
	switch op.Operation {
	case "add":
		return h.backend.AddWithBindDN(&backend.Entry{DN: op.DN, Attributes: op.Attributes}, bindDN)
	case "modify":
		changes, err := modifications(op.Changes)
		if err != nil {
			return err
		}
		return h.backend.ModifyWithBindDN(op.DN, changes, bindDN)
	case "delete":
		return h.backend.Delete(op.DN)
	default:
		return fmt.Errorf("unknown operation: %s", op.Operation)
	}
}

// HandleStreamSearch handles GET /api/v1/search/stream
func (h *Handlers) HandleStreamSearch(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	query := newQueryReader(r)
	target := query.searchTarget()
	if query.failed(w) {
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	count, err := h.streamEntries(w, target)
	if err != nil {
		h.auditLog(r, "stream search failed", "baseDN", target.baseDN, "error", err.Error())
		return
	}
	h.auditLog(r, "stream search", "baseDN", target.baseDN,
		"scope", target.scopeName, "filter", target.filterText, "results", count)
}

// streamEntries writes each search result as one JSON line and then a line with
// the count. The status is already sent, so a search error is a line too. A
// stream without a last line is cut off.
func (h *Handlers) streamEntries(w http.ResponseWriter, target searchTarget) (int, error) {
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(line any) error {
		if err := encoder.Encode(line); err != nil {
			return err
		}
		return controller.Flush()
	}

	entries, err := h.backend.Search(target.baseDN, int(target.scope), target.filter)
	if err != nil {
		return 0, errors.Join(err, send(map[string]string{"error": err.Error()}))
	}
	for _, e := range entries {
		if err := send(convertEntry(e)); err != nil {
			return 0, err
		}
	}
	return len(entries), send(map[string]any{"done": true, "count": len(entries)})
}

// Helper functions

func convertEntry(e *backend.Entry) *Entry {
	return &Entry{
		DN:         e.DN,
		Attributes: e.Attributes,
	}
}

func convertEntryWithAttrs(e *backend.Entry, attrs []string) *Entry {
	if len(attrs) == 0 {
		return convertEntry(e)
	}

	filtered := make(map[string][]string)
	for _, attr := range attrs {
		attrLower := strings.ToLower(attr)
		for k, v := range e.Attributes {
			if strings.ToLower(k) == attrLower {
				filtered[k] = v
				break
			}
		}
	}

	return &Entry{
		DN:         e.DN,
		Attributes: filtered,
	}
}

func calculateNewDN(oldDN, newRDN, newSuperior string) string {
	if newSuperior != "" {
		return newRDN + "," + newSuperior
	}
	parts := strings.SplitN(oldDN, ",", 2)
	if len(parts) == 2 {
		return newRDN + "," + parts[1]
	}
	return newRDN
}

// HandleClusterStatus handles GET /api/v1/cluster/status
func (h *Handlers) HandleClusterStatus(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	if h.clusterBackend == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
			"mode":    "standalone",
		})
		return
	}

	status := h.clusterBackend.Status()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"enabled":     true,
		"mode":        "cluster",
		"nodeId":      status.NodeID,
		"state":       status.State,
		"term":        status.Term,
		"leaderId":    status.LeaderID,
		"leaderAddr":  status.LeaderAddr,
		"commitIndex": status.CommitIndex,
		"lastApplied": status.LastApplied,
		"peers":       status.Peers,
	})
}

// HandleClusterHealth handles GET /api/v1/cluster/health
// Returns 200 if leader, 503 if not leader (for HAProxy routing)
func (h *Handlers) HandleClusterHealth(w http.ResponseWriter, r *http.Request) {
	if h.clusterBackend == nil {
		// Standalone mode - always healthy
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status": "ok",
			"mode":   "standalone",
		})
		return
	}

	isLeader := h.clusterBackend.IsLeader()
	status := map[string]interface{}{
		"status":   "ok",
		"mode":     "cluster",
		"nodeId":   h.clusterBackend.NodeID(),
		"state":    h.clusterBackend.State(),
		"isLeader": isLeader,
		"leaderId": h.clusterBackend.LeaderID(),
	}

	if isLeader {
		writeJSON(w, http.StatusOK, status)
	} else {
		// Return 503 for non-leaders (HAProxy will route writes to leader)
		writeJSON(w, http.StatusServiceUnavailable, status)
	}
}

// HandleClusterReady handles GET /api/v1/cluster/ready
// Returns 200 only when this node is leader and fully caught up (lastApplied == commitIndex).
func (h *Handlers) HandleClusterReady(w http.ResponseWriter, r *http.Request) {
	if h.clusterBackend == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status": "ok",
			"mode":   "standalone",
			"ready":  true,
		})
		return
	}

	st := h.clusterBackend.Status()
	isLeader := h.clusterBackend.IsLeader()
	caughtUp := st.LastApplied >= st.CommitIndex
	ready := isLeader && caughtUp

	status := map[string]interface{}{
		"status":      "ok",
		"mode":        "cluster",
		"nodeId":      st.NodeID,
		"state":       st.State,
		"isLeader":    isLeader,
		"leaderId":    st.LeaderID,
		"commitIndex": st.CommitIndex,
		"lastApplied": st.LastApplied,
		"caughtUp":    caughtUp,
		"ready":       ready,
	}

	if ready {
		writeJSON(w, http.StatusOK, status)
		return
	}

	writeJSON(w, http.StatusServiceUnavailable, status)
}

// HandleClusterLeader handles GET /api/v1/cluster/leader
func (h *Handlers) HandleClusterLeader(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)

	if h.clusterBackend == nil {
		writeError(w, http.StatusBadRequest, "not_cluster_mode", "server is not in cluster mode")
		return
	}

	leaderID := h.clusterBackend.LeaderID()
	leaderAddr := h.clusterBackend.LeaderAddr()

	if leaderID == 0 {
		writeError(w, http.StatusServiceUnavailable, "no_leader", "no leader elected")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"leaderId":   leaderID,
		"leaderAddr": leaderAddr,
		"isLeader":   h.clusterBackend.IsLeader(),
	})
}
