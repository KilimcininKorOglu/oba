package rest

import (
	"crypto/hmac"
	"encoding/json"
	"net/http"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// LogQueryRequest represents a log query request.
type LogQueryRequest struct {
	Level     string `json:"level,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	EndTime   string `json:"end_time,omitempty"`
	Search    string `json:"search,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// LogQueryResponse represents a log query response.
type LogQueryResponse struct {
	Entries    []logging.LogEntry `json:"entries"`
	TotalCount int                `json:"total_count"`
	Offset     int                `json:"offset"`
	Limit      int                `json:"limit"`
	HasMore    bool               `json:"has_more"`
}

// LogStatsResponse represents log statistics response.
type LogStatsResponse struct {
	TotalEntries int            `json:"total_entries"`
	MaxEntries   int            `json:"max_entries"`
	ByLevel      map[string]int `json:"by_level"`
	OldestEntry  string         `json:"oldest_entry,omitempty"`
	NewestEntry  string         `json:"newest_entry,omitempty"`
	PendingCount int            `json:"pending_entries"`
	RetryCount   int            `json:"retry_buffer_size"`
	RetryRunning bool           `json:"retry_running"`
	ClusterMode  bool           `json:"cluster_mode"`
	WriterReady  bool           `json:"writer_ready"`
}

// HandleGetLogs handles GET /api/v1/logs
func (h *Handlers) HandleGetLogs(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	query := newQueryReader(r)
	opts := query.logOptions()
	opts.Offset = query.count("offset", 0)
	opts.Limit = query.count("limit", 100)
	includeArchive := query.values.Get("include_archive")
	opts.IncludeArchive = includeArchive == "true" || includeArchive == "1"
	if query.failed(w) {
		return
	}

	entries, total, err := store.Query(opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query_failed", err.Error())
		return
	}

	response := LogQueryResponse{
		Entries:    entries,
		TotalCount: total,
		Offset:     opts.Offset,
		Limit:      opts.Limit,
		HasMore:    opts.Offset+len(entries) < total,
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleGetLogStats handles GET /api/v1/logs/stats
func (h *Handlers) HandleGetLogStats(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	stats, err := store.GetStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stats_failed", err.Error())
		return
	}

	response := LogStatsResponse{
		TotalEntries: stats.TotalEntries,
		MaxEntries:   stats.MaxEntries,
		ByLevel:      stats.ByLevel,
		PendingCount: stats.PendingCount,
		RetryCount:   stats.RetryCount,
		RetryRunning: stats.RetryRunning,
		ClusterMode:  stats.ClusterMode,
		WriterReady:  stats.WriterReady,
	}

	if !stats.OldestEntry.IsZero() {
		response.OldestEntry = stats.OldestEntry.Format(time.RFC3339)
	}
	if !stats.NewestEntry.IsZero() {
		response.NewestEntry = stats.NewestEntry.Format(time.RFC3339)
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleClearLogs handles DELETE /api/v1/logs
func (h *Handlers) HandleClearLogs(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	if err := store.Clear(); err != nil {
		writeError(w, http.StatusInternalServerError, "clear_failed", err.Error())
		return
	}

	h.auditLog(r, "logs cleared")
	writeJSON(w, http.StatusOK, map[string]string{"message": "logs cleared"})
}

// exportContentTypes holds the export formats other than JSON, the default.
var exportContentTypes = map[string]string{
	"csv":   "text/csv",
	"jsonl": "application/x-ndjson",
}

// HandleExportLogs handles GET /api/v1/logs/export
func (h *Handlers) HandleExportLogs(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	query := newQueryReader(r)
	opts := query.logOptions()
	if query.failed(w) {
		return
	}

	format := query.values.Get("format")
	contentType, known := exportContentTypes[format]
	if !known {
		format, contentType = "json", "application/json"
	}

	data, err := store.Export(format, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export_failed", err.Error())
		return
	}

	h.auditLog(r, "logs exported", "format", format)

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename=logs."+format)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	// Browsers never render the body as HTML: it is a download with a fixed
	// non-HTML type and sniffing is off.
	if _, err := w.Write(data); err != nil { // #nosec G705
		h.auditLog(r, "log export aborted", "error", err.Error())
	}
}

// getLogStore returns the log store from the logger.
func (h *Handlers) getLogStore() *logging.LogStore {
	if h.logger == nil {
		return nil
	}
	return h.logger.GetStore()
}

// HandleGetLogArchives handles GET /api/v1/logs/archives
func (h *Handlers) HandleGetLogArchives(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	archives, err := store.ListArchives()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}

	if archives == nil {
		archives = []logging.ArchiveFile{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"archives": archives,
		"count":    len(archives),
	})
}

// HandleGetLogArchiveStats handles GET /api/v1/logs/archives/stats
func (h *Handlers) HandleGetLogArchiveStats(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	stats, err := store.GetArchiveStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stats_failed", err.Error())
		return
	}
	if stats == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":        true,
		"archive_count":  stats.ArchiveCount,
		"total_size":     stats.TotalSize,
		"total_entries":  stats.TotalEntries,
		"oldest_archive": stats.OldestArchive,
		"newest_archive": stats.NewestArchive,
	})
}

// HandleArchiveLogsNow handles POST /api/v1/logs/archive
func (h *Handlers) HandleArchiveLogsNow(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	archiveFile, err := store.ArchiveNow()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "archive_failed", err.Error())
		return
	}

	h.auditLog(r, "logs archived manually")

	if archiveFile == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "no logs to archive",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"archive": archiveFile,
	})
}

// HandleCleanupArchives handles POST /api/v1/logs/archives/cleanup
func (h *Handlers) HandleCleanupArchives(w http.ResponseWriter, r *http.Request) {
	store := h.getLogStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", "log storage is not enabled")
		return
	}

	deleted, err := store.CleanupOldArchives()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cleanup_failed", err.Error())
		return
	}

	h.auditLog(r, "old archives cleaned up", "deleted", deleted)

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"deleted": deleted,
	})
}

// SetLogger sets the logger for log-related endpoints.
func (h *Handlers) SetLogger(logger logging.Logger) {
	h.logger = logger
}

// InternalLogRequest represents a log entry forwarded from another node.
type InternalLogRequest struct {
	Timestamp time.Time      `json:"timestamp"`
	Level     string         `json:"level"`
	Message   string         `json:"message"`
	Source    string         `json:"source,omitempty"`
	User      string         `json:"user,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Fields    map[string]any `json:"fields,omitempty"`
}

// HandleInternalLog handles POST /api/v1/internal/log
// Followers of an older version send their log entries here. A node of this
// version sends them over the Raft connection, so the endpoint serves only the
// upgrade of a cluster, node by node.
func (h *Handlers) HandleInternalLog(w http.ResponseWriter, r *http.Request) {
	// Validate shared secret for internal cluster communication
	if h.internalSecret != "" {
		secret := r.Header.Get("X-Internal-Secret")
		if !hmac.Equal([]byte(secret), []byte(h.internalSecret)) { // Takes the same time for every wrong secret
			writeError(w, http.StatusForbidden, "forbidden", "invalid or missing internal secret")
			return
		}
	}

	if h.clusterBackend == nil {
		writeError(w, http.StatusBadRequest, "not_cluster_mode", "server is not in cluster mode")
		return
	}

	// Only leader should accept forwarded logs
	if !h.clusterBackend.IsLeader() {
		writeError(w, http.StatusServiceUnavailable, "not_leader", "only leader accepts forwarded logs")
		return
	}

	var req InternalLogRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	if h.logger != nil {
		req.writeTo(h.logger)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
	})
}

// writeTo logs the entry. The logger of the leader sends it through Raft.
func (req *InternalLogRequest) writeTo(logger logging.Logger) {
	if req.Source != "" {
		logger = logger.WithSource(req.Source)
	}
	if req.User != "" {
		logger = logger.WithUser(req.User)
	}
	if req.RequestID != "" {
		logger = logger.WithRequestID(req.RequestID)
	}

	keyvals := make([]any, 0, 2*len(req.Fields))
	for k, v := range req.Fields {
		keyvals = append(keyvals, k, v)
	}

	write := logger.Info
	switch req.Level {
	case "debug":
		write = logger.Debug
	case "warn", "warning":
		write = logger.Warn
	case "error":
		write = logger.Error
	}
	write(req.Message, keyvals...)
}
