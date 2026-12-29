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
	"strings"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// directory is what the handlers may use of the backend. An operation on entries
// is only in the session of a user, which checks the access rights.
type directory interface {
	backend.Backend
	MovedDN(req *backend.ModifyDNRequest) (string, error)
	Stats() *storage.EngineStats
	GetLockedAccountCount() (int, error)
	GetDisabledAccountCount() int
	// RepairUIDUniqueness is only for the admin endpoint.
	RepairUIDUniqueness(dryRun bool, bindDN string) (*backend.UIDRepairReport, error)
}

// Handlers contains all REST API handlers.
type Handlers struct {
	backend       directory
	auth          *Authenticator
	aclManager    *acl.Manager
	configManager *config.ConfigManager
	logger        logging.Logger
	startTime     time.Time
	requestCount  atomic.Int64
	activeConns   atomic.Int64

	members Cluster
	logs    *logging.Collector

	// Operation counters
	bindCount    atomic.Int64
	searchCount  atomic.Int64
	addCount     atomic.Int64
	modifyCount  atomic.Int64
	deleteCount  atomic.Int64
	compareCount atomic.Int64

	// Failed login counter (last 24h tracking)
	failedLogins24h atomic.Int64

	// Buffered audit log channel
	auditCh   chan auditEntry
	auditDone chan struct{}
}

type auditEntry struct {
	logger logging.Logger
	msg    string
	fields []any
}

// NewHandlers creates new handlers.
func NewHandlers(be *backend.ObaBackend, auth *Authenticator) *Handlers {
	h := &Handlers{
		backend:   be,
		auth:      auth,
		startTime: time.Now(),
		auditCh:   make(chan auditEntry, 1024),
		auditDone: make(chan struct{}),
	}
	go h.auditWorker()
	return h
}

// session returns the directory session of the user who sent the request.
func (h *Handlers) session(r *http.Request) *backend.Session {
	return h.backend.As(BindDN(r))
}

// writeEntry answers a write with the entry as the user may read it. A user who
// may not find the entry gets only its DN. A POST gives the entry a new address.
func (h *Handlers) writeEntry(w http.ResponseWriter, r *http.Request, status int, dn string) {
	entry, err := h.session(r).Get(dn)
	if errors.Is(err, backend.ErrEntryNotFound) {
		entry, err = backend.NewEntry(dn), nil
	}
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	if r.Method == http.MethodPost {
		w.Header().Set("Location", "/api/v1/entries/"+url.PathEscape(entry.DN))
	}
	writeJSON(w, status, convertEntry(entry, h.allAttributes()))
}

// SetACLManager sets the ACL manager for ACL-related endpoints.
func (h *Handlers) SetACLManager(m *acl.Manager) {
	h.aclManager = m
}

// SetConfigManager sets the config manager for config-related endpoints.
func (h *Handlers) SetConfigManager(m *config.ConfigManager) {
	h.configManager = m
}

// IncrementConnections increments active connection count.
func (h *Handlers) IncrementConnections() {
	h.activeConns.Add(1)
}

// DecrementConnections decrements active connection count.
func (h *Handlers) DecrementConnections() {
	h.activeConns.Add(-1)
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
func (h *Handlers) auditLog(r *http.Request, msg string, keyvals ...any) {
	h.auditLogWithUser(r, "", msg, keyvals...)
}

// auditLogWithUser logs an audit message with explicit user (for login)
func (h *Handlers) auditLogWithUser(r *http.Request, user string, msg string, keyvals ...any) {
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

	fields := append([]any(nil), keyvals...)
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
	h.requestCount.Add(1)
	h.bindCount.Add(1)

	var req BindRequest
	if !readBody(w, r, maxLoginSize, &req) {
		return
	}

	token, err := h.auth.Authenticate(req.DN, req.Password)
	if err != nil {
		h.failedLogins24h.Add(1)
		status, code, msg := mapBackendError(err)
		h.auditLogWithUser(r, req.DN, "login failed: "+msg)
		writeError(w, status, code, msg)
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

// HandleWhoAmI handles GET /api/v1/auth/whoami. A page that was loaded again has
// only the cookie, which it cannot read.
func (h *Handlers) HandleWhoAmI(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	writeJSON(w, http.StatusOK, map[string]string{"dn": BindDN(r)})
}

// entryDN returns the DN in the path of the request. The router has decoded it.
// Without a DN it writes the error and returns false.
func entryDN(w http.ResponseWriter, r *http.Request) (string, bool) {
	dn := Param(r, "dn")
	if dn == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
	}
	return dn, dn != ""
}

// HandleGetEntry handles GET /api/v1/entries/{dn}
func (h *Handlers) HandleGetEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	entry, err := h.session(r).Get(dn)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "get entry", "dn", dn)
	writeJSON(w, http.StatusOK, convertEntry(entry, h.allAttributes()))
}

// HandleSearch handles GET /api/v1/search
func (h *Handlers) HandleSearch(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	h.searchCount.Add(1)

	query := newQueryReader(r)
	target := query.searchTarget()
	offset := query.count("offset", 0)
	limit := query.count("limit", 0)
	timeLimit := query.count("timeLimit", 0)
	attributes := query.list("attributes")
	if query.failed(w) {
		return
	}

	entries, err := h.search(r.Context(), h.session(r), target, time.Duration(timeLimit)*time.Second)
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
	selection := h.allAttributes()
	if len(attributes) > 0 {
		selection = h.backend.Select(attributes...)
	}
	result := make([]*Entry, 0, end-start)
	for _, e := range entries[start:end] {
		result = append(result, convertEntry(e, selection))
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

// search runs the search with the rights of the session. A time limit of zero
// means no limit.
func (h *Handlers) search(ctx context.Context, session *backend.Session, target searchTarget, timeLimit time.Duration) ([]*backend.Entry, error) {
	req := backend.SearchRequest{
		BaseDN:    target.baseDN,
		Scope:     storage.Scope(target.scope),
		Filter:    target.filter,
		TimeLimit: timeLimit,
	}
	entries, err := session.Search(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 && target.scope == ldap.ScopeSingleLevel && target.filter == nil {
		return h.childrenFromSubtree(ctx, session, req)
	}
	return entries, nil
}

// childrenFromSubtree finds the children of a base entry that is not stored, so
// that a listing shows them. When the children are not stored either, it
// returns a container for each one that has stored descendants.
func (h *Handlers) childrenFromSubtree(ctx context.Context, session *backend.Session, req backend.SearchRequest) ([]*backend.Entry, error) {
	req.Scope = storage.ScopeSubtree
	subtree, err := session.Search(ctx, req)
	if err != nil {
		return nil, err
	}

	base, err := h.backend.ParseDN(req.BaseDN)
	if err != nil {
		return nil, err
	}
	var children []*backend.Entry
	containers := make(map[schema.Key]*backend.Entry)
	for _, entry := range subtree {
		name, err := h.backend.ParseDN(entry.DN)
		if err != nil {
			return nil, err
		}
		switch levels := name.Depth() - base.Depth(); {
		case levels == 1:
			children = append(children, entry)
		case levels > 1:
			child := name.Above(levels - 1)
			containers[child.Key()] = newContainer(child)
		}
	}
	if len(children) > 0 {
		return children, nil
	}
	return slices.SortedFunc(maps.Values(containers), func(a, b *backend.Entry) int {
		return strings.Compare(a.DN, b.DN)
	}), nil
}

func newContainer(name schema.DN) *backend.Entry {
	entry := backend.NewEntry(name.String())
	entry.SetAttribute("objectClass", "top", "organizationalUnit")
	for _, value := range name.Name().Values {
		entry.SetAttribute(value.Type, value.Value)
	}
	return entry
}

// HandleAddEntry handles POST /api/v1/entries
func (h *Handlers) HandleAddEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	h.addCount.Add(1)

	var req AddRequest
	if !readBody(w, r, maxBodySize, &req) {
		return
	}

	if req.DN == "" {
		writeError(w, http.StatusBadRequest, "missing_dn", "DN is required")
		return
	}

	entry := &backend.Entry{
		DN:         req.DN,
		Attributes: attributeTexts(req.Attributes),
	}

	if err := h.session(r).Add(entry); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry added", "dn", req.DN)
	h.writeEntry(w, r, http.StatusCreated, req.DN)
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
		converted[i] = backend.Modification{Type: modType, Attribute: c.Attribute, Values: toTexts(c.Values)}
	}
	return converted, nil
}

// HandleModifyEntry handles PATCH /api/v1/entries/{dn}
func (h *Handlers) HandleModifyEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	h.modifyCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	var req ModifyRequest
	if !readBody(w, r, maxBodySize, &req) {
		return
	}

	changes, err := modifications(req.Changes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_operation", err.Error())
		return
	}

	if err := h.session(r).Modify(dn, changes); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry modified", "dn", dn, "changes", len(changes))
	h.writeEntry(w, r, http.StatusOK, dn)
}

// HandleDeleteEntry handles DELETE /api/v1/entries/{dn}
func (h *Handlers) HandleDeleteEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	h.deleteCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	if err := h.session(r).Delete(dn); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry deleted", "dn", dn)
	w.WriteHeader(http.StatusNoContent)
}

// HandleDisableEntry handles POST /api/v1/entries/{dn}/disable
func (h *Handlers) HandleDisableEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	changes := []backend.Modification{
		{Type: backend.ModReplace, Attribute: "obaDisabled", Values: []string{"TRUE"}},
	}

	if err := h.session(r).Modify(dn, changes); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "user disabled", "dn", dn)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "disabled": true})
}

// HandleEnableEntry handles POST /api/v1/entries/{dn}/enable
func (h *Handlers) HandleEnableEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	// A replace without values allows that the account is not disabled.
	changes := []backend.Modification{{Type: backend.ModReplace, Attribute: "obaDisabled"}}

	if err := h.session(r).Modify(dn, changes); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "user enabled", "dn", dn)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "disabled": false})
}

// HandleUnlockEntry handles POST /api/v1/entries/{dn}/unlock
func (h *Handlers) HandleUnlockEntry(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	if err := h.session(r).UnlockAccount(dn); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "account unlocked", "dn", dn)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "locked": false})
}

// HandleGetLockStatus handles GET /api/v1/entries/{dn}/lock-status
func (h *Handlers) HandleGetLockStatus(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	locked, err := h.session(r).LockStatus(dn)
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"dn": dn, "locked": locked})
}

// maxLockStatuses limits the accounts of one request.
const maxLockStatuses = 1000

// AccountLock is the lock status of one account, or the reason why it is not known.
type AccountLock struct {
	DN     string `json:"dn"`
	Locked bool   `json:"locked"`
	Error  string `json:"error,omitempty"`
}

// HandleGetLockStatuses handles POST /api/v1/lock-status. It changes nothing: the
// DNs of many accounts do not fit in a URL.
func (h *Handlers) HandleGetLockStatuses(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	var body struct {
		DNs []string `json:"dns"`
	}
	if !readBody(w, r, maxBodySize, &body) {
		return
	}
	if len(body.DNs) == 0 || len(body.DNs) > maxLockStatuses {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("dns must have 1 to %d values", maxLockStatuses))
		return
	}

	session := h.session(r)
	accounts := make([]AccountLock, len(body.DNs))
	for i, dn := range body.DNs {
		accounts[i].DN = dn
		locked, err := session.LockStatus(dn)
		if err != nil {
			_, accounts[i].Error, _ = mapBackendError(err)
			continue
		}
		accounts[i].Locked = locked
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

// HandleModifyDN handles POST /api/v1/entries/{dn}/move
func (h *Handlers) HandleModifyDN(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	dn, ok := entryDN(w, r)
	if !ok {
		return
	}

	var req ModifyDNRequest
	if !readBody(w, r, maxBodySize, &req) {
		return
	}

	if req.NewRDN == "" {
		writeError(w, http.StatusBadRequest, "missing_new_rdn", "newRDN is required")
		return
	}

	// Use backend's ModifyDN which handles cluster mode atomically
	modifyReq := &backend.ModifyDNRequest{
		DN:           dn,
		NewRDN:       req.NewRDN,
		DeleteOldRDN: req.DeleteOldRDN,
		NewSuperior:  req.NewSuperior,
	}

	newDN, err := h.backend.MovedDN(modifyReq)
	if err == nil {
		err = h.session(r).ModifyDN(modifyReq)
	}
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "entry moved", "oldDN", dn, "newDN", newDN)
	h.writeEntry(w, r, http.StatusOK, newDN)
}

// HandleCompare handles POST /api/v1/compare
func (h *Handlers) HandleCompare(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)
	h.compareCount.Add(1)

	var req CompareRequest
	if !readBody(w, r, maxBodySize, &req) {
		return
	}

	match, err := h.session(r).Compare(req.DN, req.Attribute, string(req.Value))
	if err != nil && !errors.Is(err, backend.ErrNoSuchAttribute) {
		status, code, msg := mapBackendError(err)
		if errors.Is(err, backend.ErrAccountLocked) {
			status = http.StatusForbidden // The login of the client itself is valid.
		}
		writeError(w, status, code, msg)
		return
	}

	h.auditLog(r, "compare", "dn", req.DN, "attribute", req.Attribute, "match", match)
	writeJSON(w, http.StatusOK, CompareResponse{Match: match})
}

// HandleHealth handles GET /api/v1/health
func (h *Handlers) HandleHealth(w http.ResponseWriter, r *http.Request) {
	uptime := time.Since(h.startTime)

	writeJSON(w, http.StatusOK, HealthResponse{
		Status:      "ok",
		Version:     "1.1.1",
		Uptime:      uptime.String(),
		UptimeSecs:  int64(uptime.Seconds()),
		StartTime:   h.startTime,
		Connections: int(h.activeConns.Load()),
		Requests:    h.requestCount.Load(),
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
	lockedAccounts, err := h.backend.GetLockedAccountCount()
	if err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	securityStats := SecurityStats{
		LockedAccounts:   lockedAccounts,
		DisabledAccounts: h.backend.GetDisabledAccountCount(),
		FailedLogins24h:  int(h.failedLogins24h.Load()),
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
		Binds:    h.bindCount.Load(),
		Searches: h.searchCount.Load(),
		Adds:     h.addCount.Load(),
		Modifies: h.modifyCount.Load(),
		Deletes:  h.deleteCount.Load(),
		Compares: h.compareCount.Load(),
	}

	// Get timezone
	zone, _ := time.Now().Zone()

	writeJSON(w, http.StatusOK, StatsResponse{
		Status:      "ok",
		Version:     "1.1.1",
		Uptime:      uptime.String(),
		UptimeSecs:  int64(uptime.Seconds()),
		StartTime:   h.startTime,
		Connections: int(h.activeConns.Load()),
		Requests:    h.requestCount.Load(),
		Timezone:    zone,
		Storage:     storageStats,
		Security:    securityStats,
		System:      systemStats,
		Operations:  operationStats,
	})
}

// HandleBulk handles POST /api/v1/bulk
func (h *Handlers) HandleBulk(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	var req BulkRequest
	if !readBody(w, r, maxBodySize, &req) {
		return
	}

	if len(req.Operations) == 0 {
		writeError(w, http.StatusBadRequest, "empty_operations", "at least one operation is required")
		return
	}

	results, succeeded, failed := runBulk(h.session(r), req)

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
func runBulk(session *backend.Session, req BulkRequest) (results []BulkOperationResult, succeeded, failed int) {
	results = make([]BulkOperationResult, len(req.Operations))
	for i, op := range req.Operations {
		result := &results[i]
		*result = BulkOperationResult{Index: i, DN: op.DN, Operation: op.Operation}

		if req.StopOnError && failed > 0 {
			result.Error = "skipped due to previous error"
			continue
		}
		if err := runBulkOperation(session, op); err != nil {
			result.Error = err.Error()
			code, _ := backend.LDAPResult(err)
			result.ResultCode = int(code)
			failed++
			continue
		}
		result.Success = true
		succeeded++
	}
	return results, succeeded, failed
}

func runBulkOperation(session *backend.Session, op BulkOperation) error {
	switch op.Operation {
	case "add":
		return session.Add(&backend.Entry{DN: op.DN, Attributes: attributeTexts(op.Attributes)})
	case "modify":
		changes, err := modifications(op.Changes)
		if err != nil {
			return err
		}
		return session.Modify(op.DN, changes)
	case "delete":
		return session.Delete(op.DN)
	default:
		return fmt.Errorf("unknown operation: %s", op.Operation)
	}
}

// HandleStreamSearch handles GET /api/v1/search/stream
func (h *Handlers) HandleStreamSearch(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	query := newQueryReader(r)
	target := query.searchTarget()
	if query.failed(w) {
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	count, err := h.streamEntries(r.Context(), w, h.session(r), target)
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
func (h *Handlers) streamEntries(ctx context.Context, w http.ResponseWriter, session *backend.Session, target searchTarget) (int, error) {
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(line any) error {
		if err := encoder.Encode(line); err != nil {
			return err
		}
		return controller.Flush()
	}

	entries, err := session.Search(ctx, backend.SearchRequest{
		BaseDN: target.baseDN, Scope: storage.Scope(target.scope), Filter: target.filter,
	})
	if err != nil {
		return 0, errors.Join(err, send(map[string]string{"error": err.Error()}))
	}
	selection := h.allAttributes()
	for _, e := range entries {
		if err := send(convertEntry(e, selection)); err != nil {
			return 0, err
		}
	}
	return len(entries), send(map[string]any{"done": true, "count": len(entries)})
}

// Helper functions

// allAttributes selects the operational attributes too, because the panel shows
// for example if an account is disabled.
func (h *Handlers) allAttributes() *backend.Selection {
	return h.backend.Select("*", "+")
}

func convertEntry(e *backend.Entry, selection *backend.Selection) *Entry {
	entry := &Entry{DN: e.DN, Attributes: make(map[string][]Value)}
	for _, attribute := range selection.Of(e) {
		entry.Attributes[attribute.Name] = toValues(attribute.Values)
	}
	return entry
}
