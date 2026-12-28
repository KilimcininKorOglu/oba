package rest

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
)

// missingNodesHeader names the servers whose logs an export does not hold.
const missingNodesHeader = "X-Missing-Nodes"

// LogQueryResponse represents a log query response.
type LogQueryResponse struct {
	Entries      []logging.LogEntry `json:"entries"`
	TotalCount   int                `json:"total_count"`
	Offset       int                `json:"offset"`
	Limit        int                `json:"limit"`
	HasMore      bool               `json:"has_more"`
	MissingNodes []uint64           `json:"missing_nodes,omitempty"` // Servers that did not answer
}

// LogStatsResponse represents log statistics response.
type LogStatsResponse struct {
	TotalEntries int            `json:"total_entries"`
	MaxEntries   int            `json:"max_entries"`
	ByLevel      map[string]int `json:"by_level"`
	OldestEntry  string         `json:"oldest_entry,omitempty"`
	NewestEntry  string         `json:"newest_entry,omitempty"`
	MissingNodes []uint64       `json:"missing_nodes,omitempty"`
}

// SetLogger sets the logger for the audit log. The log endpoints read its store
// until SetLogCollector names the stores of all servers.
func (h *Handlers) SetLogger(logger logging.Logger) {
	h.logger = logger
	h.logs = logging.NewStoreCollector(logger.GetStore)
}

// SetLogCollector sets the source of the log endpoints.
func (h *Handlers) SetLogCollector(logs *logging.Collector) { h.logs = logs }

// logsEnabled answers the request when there is no source of logs.
func (h *Handlers) logsEnabled(w http.ResponseWriter) bool {
	if h.logs == nil {
		writeLogError(w, "", logging.ErrStoreDisabled)
	}
	return h.logs != nil
}

func writeLogError(w http.ResponseWriter, code string, err error) {
	if errors.Is(err, logging.ErrStoreDisabled) {
		writeError(w, http.StatusServiceUnavailable, "log_store_disabled", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, code, err.Error())
}

// writeLogAnswer names the servers that did not answer, if there are any.
func writeLogAnswer(w http.ResponseWriter, answer map[string]any, missing []uint64) {
	if len(missing) > 0 {
		answer["missing_nodes"] = missing
	}
	writeJSON(w, http.StatusOK, answer)
}

// HandleGetLogs handles GET /api/v1/logs
func (h *Handlers) HandleGetLogs(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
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

	page, err := h.logs.Query(r.Context(), opts)
	if err != nil {
		writeLogError(w, "query_failed", err)
		return
	}
	writeJSON(w, http.StatusOK, LogQueryResponse{
		Entries:      page.Entries,
		TotalCount:   page.Total,
		Offset:       opts.Offset,
		Limit:        opts.Limit,
		HasMore:      opts.Offset+len(page.Entries) < page.Total,
		MissingNodes: page.Missing,
	})
}

// HandleGetLogStats handles GET /api/v1/logs/stats
func (h *Handlers) HandleGetLogStats(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
		return
	}
	stats, missing, err := h.logs.Stats(r.Context())
	if err != nil {
		writeLogError(w, "stats_failed", err)
		return
	}
	response := LogStatsResponse{
		TotalEntries: stats.TotalEntries,
		MaxEntries:   stats.MaxEntries,
		ByLevel:      stats.ByLevel,
		MissingNodes: missing,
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
	if !h.logsEnabled(w) {
		return
	}
	missing, err := h.logs.Clear(r.Context())
	if err != nil {
		writeLogError(w, "clear_failed", err)
		return
	}
	h.auditLog(r, "logs cleared", "missingNodes", missing)
	writeLogAnswer(w, map[string]any{"message": "logs cleared"}, missing)
}

// exportContentTypes holds the export formats other than JSON, the default.
var exportContentTypes = map[string]string{
	"csv":   "text/csv",
	"jsonl": "application/x-ndjson",
}

// HandleExportLogs handles GET /api/v1/logs/export
func (h *Handlers) HandleExportLogs(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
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

	page, err := h.logs.Query(r.Context(), opts)
	if err != nil {
		writeLogError(w, "export_failed", err)
		return
	}
	data, err := logging.Export(format, page.Entries)
	if err != nil {
		writeLogError(w, "export_failed", err)
		return
	}
	h.auditLog(r, "logs exported", "format", format, "missingNodes", page.Missing)

	if len(page.Missing) > 0 {
		w.Header().Set(missingNodesHeader, joinIDs(page.Missing))
	}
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

func joinIDs(ids []uint64) string {
	texts := make([]string, len(ids))
	for i, id := range ids {
		texts[i] = strconv.FormatUint(id, 10)
	}
	return strings.Join(texts, ", ")
}

// HandleGetLogArchives handles GET /api/v1/logs/archives
func (h *Handlers) HandleGetLogArchives(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
		return
	}
	archives, missing, err := h.logs.Archives(r.Context())
	if err != nil {
		writeLogError(w, "list_failed", err)
		return
	}
	writeLogAnswer(w, map[string]any{"archives": archives, "count": len(archives)}, missing)
}

// HandleGetLogArchiveStats handles GET /api/v1/logs/archives/stats
func (h *Handlers) HandleGetLogArchiveStats(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
		return
	}
	stats, missing, err := h.logs.ArchiveStats(r.Context())
	if err != nil {
		writeLogError(w, "stats_failed", err)
		return
	}
	if stats == nil {
		writeLogAnswer(w, map[string]any{"enabled": false}, missing)
		return
	}
	writeLogAnswer(w, map[string]any{
		"enabled":        true,
		"archive_count":  stats.ArchiveCount,
		"total_size":     stats.TotalSize,
		"total_entries":  stats.TotalEntries,
		"oldest_archive": stats.OldestArchive,
		"newest_archive": stats.NewestArchive,
	}, missing)
}

// HandleArchiveLogsNow handles POST /api/v1/logs/archive
func (h *Handlers) HandleArchiveLogsNow(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
		return
	}
	archives, missing, err := h.logs.ArchiveNow(r.Context())
	if err != nil {
		writeLogError(w, "archive_failed", err)
		return
	}
	h.auditLog(r, "logs archived manually", "missingNodes", missing)
	writeLogAnswer(w, map[string]any{"success": true, "archives": archives}, missing)
}

// HandleCleanupArchives handles POST /api/v1/logs/archives/cleanup
func (h *Handlers) HandleCleanupArchives(w http.ResponseWriter, r *http.Request) {
	if !h.logsEnabled(w) {
		return
	}
	deleted, missing, err := h.logs.Cleanup(r.Context())
	if err != nil {
		writeLogError(w, "cleanup_failed", err)
		return
	}
	h.auditLog(r, "old archives cleaned up", "deleted", deleted, "missingNodes", missing)
	writeLogAnswer(w, map[string]any{"success": true, "deleted": deleted}, missing)
}

// HandleActivities handles GET /api/v1/activities
func (h *Handlers) HandleActivities(w http.ResponseWriter, r *http.Request) {
	limit := 10
	if asked, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && asked > 0 && asked <= 100 {
		limit = asked
	}
	activities := []ActivityEntry{}
	var page logging.LogPage
	if h.logs != nil {
		var err error
		page, err = h.logs.Query(r.Context(), logging.QueryOptions{Limit: limit})
		if err != nil && !errors.Is(err, logging.ErrStoreDisabled) {
			writeLogError(w, "query_failed", err)
			return
		}
	}
	for _, log := range page.Entries {
		activities = append(activities, ActivityEntry{
			Timestamp: log.Timestamp,
			Type:      log.Level,
			User:      log.User,
			Message:   log.Message,
			Source:    log.Source,
		})
	}
	writeLogAnswer(w, map[string]any{"activities": activities, "count": len(activities)}, page.Missing)
}
