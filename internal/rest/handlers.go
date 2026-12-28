package rest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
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
	query := r.URL.Query()

	baseDN := query.Get("baseDN")
	if baseDN == "" {
		writeError(w, http.StatusBadRequest, "missing_base_dn", "baseDN is required")
		return
	}

	scopeStr := query.Get("scope")
	scope := ldap.ScopeWholeSubtree
	switch scopeStr {
	case "base":
		scope = ldap.ScopeBaseObject
	case "one":
		scope = ldap.ScopeSingleLevel
	case "sub", "":
		scope = ldap.ScopeWholeSubtree
	default:
		writeError(w, http.StatusBadRequest, "invalid_scope", "scope must be base, one, or sub")
		return
	}

	// Parse filter if provided
	var searchFilter *filter.Filter
	filterStr := query.Get("filter")
	if filterStr != "" {
		var err error
		searchFilter, err = filter.Parse(filterStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_filter", "invalid filter syntax: "+err.Error())
			return
		}
	}

	offset := 0
	if o := query.Get("offset"); o != "" {
		offset, _ = strconv.Atoi(o)
		if offset < 0 {
			offset = 0
		}
	}

	limit := 0
	if l := query.Get("limit"); l != "" {
		limit, _ = strconv.Atoi(l)
		if limit < 0 {
			limit = 0
		}
	}

	var requestedAttrs []string
	if attrs := query.Get("attributes"); attrs != "" {
		requestedAttrs = strings.Split(attrs, ",")
		for i := range requestedAttrs {
			requestedAttrs[i] = strings.TrimSpace(requestedAttrs[i])
		}
	}

	timeLimit := 0
	if tl := query.Get("timeLimit"); tl != "" {
		timeLimit, _ = strconv.Atoi(tl)
	}

	ctx := r.Context()
	if timeLimit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeLimit)*time.Second)
		defer cancel()
	}

	searchDone := make(chan struct{})
	var entries []*backend.Entry
	var searchErr error

	go func() {
		entries, searchErr = h.backend.Search(baseDN, int(scope), searchFilter)
		close(searchDone)
	}()

	select {
	case <-ctx.Done():
		writeError(w, http.StatusRequestTimeout, "time_limit_exceeded", "search time limit exceeded")
		return
	case <-searchDone:
		if searchErr != nil {
			status, code, msg := mapBackendError(searchErr)
			writeError(w, status, code, msg)
			return
		}
	}

	// Fallback path for one-level queries without filter:
	// if radix base node is missing but descendants exist, derive direct children
	// from subtree results so UI listing does not appear empty.
	if scope == ldap.ScopeSingleLevel && searchFilter == nil && len(entries) == 0 {
		subtreeFilter := filter.NewPresentFilter("objectClass")
		subtreeEntries, err := h.backend.Search(baseDN, int(ldap.ScopeWholeSubtree), subtreeFilter)
		if err == nil {
			directChildren := make([]*backend.Entry, 0, len(subtreeEntries))
			for _, entry := range subtreeEntries {
				ok, relErr := radix.IsDirectChildOf(entry.DN, baseDN)
				if relErr == nil && ok {
					directChildren = append(directChildren, entry)
				}
			}
			if len(directChildren) > 0 {
				entries = directChildren
			} else {
				// If direct children are missing from index, synthesize one-level containers
				// (for example ou=users/ou=groups) from deeper descendants.
				synth := make(map[string]*backend.Entry)
				for _, entry := range subtreeEntries {
					parentDN, pErr := radix.GetParentDN(entry.DN)
					for pErr == nil && parentDN != "" {
						isDirect, relErr := radix.IsDirectChildOf(parentDN, baseDN)
						if relErr != nil {
							break
						}
						if isDirect {
							if _, exists := synth[parentDN]; !exists {
								e := backend.NewEntry(parentDN)
								e.SetAttribute("objectClass", "top", "organizationalUnit")
								if rdn, rErr := radix.GetRDN(parentDN); rErr == nil {
									parts := strings.SplitN(rdn, "=", 2)
									if len(parts) == 2 {
										e.SetAttribute(parts[0], parts[1])
									}
								}
								synth[parentDN] = e
							}
							break
						}
						parentDN, pErr = radix.GetParentDN(parentDN)
					}
				}
				if len(synth) > 0 {
					entries = make([]*backend.Entry, 0, len(synth))
					for _, e := range synth {
						entries = append(entries, e)
					}
					sort.Slice(entries, func(i, j int) bool {
						return entries[i].DN < entries[j].DN
					})
				}
			}
		}
	}

	totalCount := len(entries)

	hasMore := false
	if offset > 0 {
		if offset >= len(entries) {
			entries = nil
		} else {
			entries = entries[offset:]
		}
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
		hasMore = true
	}

	result := make([]*Entry, len(entries))
	for i, e := range entries {
		result[i] = convertEntryWithAttrs(e, requestedAttrs)
	}

	// Log with meaningful filter value
	logFilter := filterStr
	if logFilter == "" {
		logFilter = "*"
	}
	logScope := scopeStr
	if logScope == "" {
		logScope = "sub"
	}
	h.auditLog(r, "search", "baseDN", baseDN, "scope", logScope, "filter", logFilter, "results", len(result))

	writeJSON(w, http.StatusOK, SearchResponse{
		Entries:    result,
		TotalCount: totalCount,
		Offset:     offset,
		Limit:      limit,
		HasMore:    hasMore,
	})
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

	changes := make([]backend.Modification, len(req.Changes))
	for i, c := range req.Changes {
		var modType backend.ModificationType
		switch c.Operation {
		case "add":
			modType = backend.ModAdd
		case "delete":
			modType = backend.ModDelete
		case "replace":
			modType = backend.ModReplace
		default:
			writeError(w, http.StatusBadRequest, "invalid_operation", "operation must be add, delete, or replace")
			return
		}

		changes[i] = backend.Modification{
			Type:      modType,
			Attribute: c.Attribute,
			Values:    c.Values,
		}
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

	bindDN := BindDN(r)
	results := make([]BulkOperationResult, len(req.Operations))
	succeeded := 0
	failed := 0

	for i, op := range req.Operations {
		result := BulkOperationResult{
			Index:     i,
			DN:        op.DN,
			Operation: op.Operation,
		}

		var err error
		switch op.Operation {
		case "add":
			entry := &backend.Entry{
				DN:         op.DN,
				Attributes: op.Attributes,
			}
			err = h.backend.AddWithBindDN(entry, bindDN)

		case "modify":
			changes := make([]backend.Modification, len(op.Changes))
			for j, c := range op.Changes {
				var modType backend.ModificationType
				switch c.Operation {
				case "add":
					modType = backend.ModAdd
				case "delete":
					modType = backend.ModDelete
				case "replace":
					modType = backend.ModReplace
				}
				changes[j] = backend.Modification{
					Type:      modType,
					Attribute: c.Attribute,
					Values:    c.Values,
				}
			}
			err = h.backend.ModifyWithBindDN(op.DN, changes, bindDN)

		case "delete":
			err = h.backend.Delete(op.DN)

		default:
			err = fmt.Errorf("unknown operation: %s", op.Operation)
		}

		if err != nil {
			result.Success = false
			result.Error = err.Error()
			result.ResultCode = ldapResultCodeFromError(err)
			failed++

			if req.StopOnError {
				results[i] = result
				for j := i + 1; j < len(req.Operations); j++ {
					results[j] = BulkOperationResult{
						Index:     j,
						DN:        req.Operations[j].DN,
						Operation: req.Operations[j].Operation,
						Success:   false,
						Error:     "skipped due to previous error",
					}
				}
				break
			}
		} else {
			result.Success = true
			succeeded++
		}

		results[i] = result
	}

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

// HandleStreamSearch handles GET /api/v1/search/stream
func (h *Handlers) HandleStreamSearch(w http.ResponseWriter, r *http.Request) {
	atomic.AddInt64(&h.requestCount, 1)
	query := r.URL.Query()

	baseDN := query.Get("baseDN")
	if baseDN == "" {
		writeError(w, http.StatusBadRequest, "missing_base_dn", "baseDN is required")
		return
	}

	scopeStr := query.Get("scope")
	scope := ldap.ScopeWholeSubtree
	switch scopeStr {
	case "base":
		scope = ldap.ScopeBaseObject
	case "one":
		scope = ldap.ScopeSingleLevel
	}

	// Parse filter if provided
	var searchFilter *filter.Filter
	filterStr := query.Get("filter")
	if filterStr != "" {
		var err error
		searchFilter, err = filter.Parse(filterStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_filter", "invalid filter syntax: "+err.Error())
			return
		}
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	count, err := h.streamEntries(w, baseDN, scope, searchFilter)
	if err != nil {
		h.auditLog(r, "stream search failed", "baseDN", baseDN, "error", err.Error())
		return
	}

	// Log with meaningful values
	h.auditLog(r, "stream search", "baseDN", baseDN,
		"scope", cmp.Or(scopeStr, "sub"), "filter", cmp.Or(filterStr, "*"), "results", count)
}

// streamEntries writes each search result as one JSON line and then a line with
// the count. The status is already sent, so a search error is a line too. A
// stream without a last line is cut off.
func (h *Handlers) streamEntries(w http.ResponseWriter, baseDN string, scope ldap.SearchScope, f *filter.Filter) (int, error) {
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(line any) error {
		if err := encoder.Encode(line); err != nil {
			return err
		}
		return controller.Flush()
	}

	entries, err := h.backend.Search(baseDN, int(scope), f)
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

func parseRDN(rdn string) (string, string) {
	parts := strings.SplitN(rdn, "=", 2)
	if len(parts) == 2 {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	return "", ""
}

func copyAttributes(attrs map[string][]string) map[string][]string {
	result := make(map[string][]string)
	for k, v := range attrs {
		copied := make([]string, len(v))
		copy(copied, v)
		result[k] = copied
	}
	return result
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
