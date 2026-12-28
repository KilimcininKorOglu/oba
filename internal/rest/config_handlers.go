package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/config"
)

// HandleGetPublicConfig handles GET /api/v1/config/public (no auth required)
func (h *Handlers) HandleGetPublicConfig(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	cfg := h.configManager.GetConfig()
	publicConfig := map[string]any{
		"baseDN": cfg.Directory.BaseDN,
	}

	writeJSON(w, http.StatusOK, publicConfig)
}

// HandleGetConfig handles GET /api/v1/config
func (h *Handlers) HandleGetConfig(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	configJSON := h.configManager.ToJSON()
	writeJSON(w, http.StatusOK, configJSON)
}

// HandleGetConfigSection handles GET /api/v1/config/{section}
func (h *Handlers) HandleGetConfigSection(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	section := extractConfigSection(r.URL.Path)
	if section == "" {
		writeError(w, http.StatusBadRequest, "invalid_section", "section name required")
		return
	}

	data, err := h.configManager.GetSection(section)
	if err != nil {
		writeError(w, http.StatusNotFound, "section_not_found", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, data)
}

// HandleUpdateConfigSection handles PATCH /api/v1/config/{section}
func (h *Handlers) HandleUpdateConfigSection(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	section := extractConfigSection(r.URL.Path)
	if section == "" {
		writeError(w, http.StatusBadRequest, "invalid_section", "section name required")
		return
	}

	var data map[string]any
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if h.clusterBackend != nil {
		h.replicateConfigSection(w, r, section, data)
		return
	}

	// Standalone mode - direct update
	err := h.configManager.UpdateSection(section, data)
	if err != nil && !errors.Is(err, config.ErrNotSaved) {
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}

	// Get updated section
	updated, _ := h.configManager.GetSection(section)

	h.auditLog(r, "config updated", "section", section)
	h.writeSaved(w, http.StatusOK, map[string]any{
		"message": "config section updated",
		"section": section,
		"config":  updated,
	}, err)
}

// writeSaved answers a change that is active. saveErr tells why the file does
// not hold it.
func (h *Handlers) writeSaved(w http.ResponseWriter, status int, answer map[string]any, saveErr error) {
	answer["saved"] = saveErr == nil
	if saveErr != nil {
		answer["saveError"] = saveErr.Error()
	}
	writeJSON(w, status, answer)
}

// replicateConfigSection writes a valid config change to the Raft log.
func (h *Handlers) replicateConfigSection(w http.ResponseWriter, r *http.Request, section string, data map[string]any) {
	if !h.clusterBackend.IsLeader() {
		writeError(w, http.StatusServiceUnavailable, "not_leader",
			"not leader, redirect to: "+h.clusterBackend.LeaderAddr())
		return
	}

	values, err := config.ToStringMap(data)
	if err == nil {
		err = h.configManager.CheckUpdate(section, values)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}

	version := h.configManager.GetVersion() + 1
	if err := h.clusterBackend.ProposeConfigChange(section, values, version); err != nil {
		writeError(w, http.StatusInternalServerError, "replication_failed", err.Error())
		return
	}

	h.auditLog(r, "config updated via Raft", "section", section)
	writeJSON(w, http.StatusOK, map[string]any{
		"message":    "config section updated and replicated",
		"section":    section,
		"replicated": true,
	})
}

// HandleReloadConfig handles POST /api/v1/config/reload
func (h *Handlers) HandleReloadConfig(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	if h.configManager.GetConfigFile() == "" {
		writeError(w, http.StatusBadRequest, "reload_not_supported", "config reload requires file-based configuration")
		return
	}

	if err := h.configManager.Reload(); err != nil {
		writeError(w, http.StatusInternalServerError, "reload_failed", err.Error())
		return
	}

	h.auditLog(r, "config reloaded")
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "config reloaded",
	})
}

// HandleSaveConfig handles POST /api/v1/config/save
func (h *Handlers) HandleSaveConfig(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	if h.configManager.GetConfigFile() == "" {
		writeError(w, http.StatusBadRequest, "save_not_supported", "config save requires file-based configuration")
		return
	}

	if err := h.configManager.SaveToFile(); err != nil {
		writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}

	h.auditLog(r, "config saved to file", "filePath", h.configManager.GetConfigFile())
	writeJSON(w, http.StatusOK, map[string]string{
		"message":  "config saved",
		"filePath": h.configManager.GetConfigFile(),
	})
}

// HandleValidateConfig handles POST /api/v1/config/validate
func (h *Handlers) HandleValidateConfig(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.configManager == nil {
		writeError(w, http.StatusServiceUnavailable, "config_not_configured", "config manager not configured")
		return
	}

	// A value that the request leaves out keeps its present value.
	req := h.configManager.ToJSON()
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if errs := h.configManager.ValidateJSON(req); len(errs) > 0 {
		messages := make([]string, len(errs))
		for i, err := range errs {
			messages[i] = err.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "errors": messages})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":   true,
		"message": "config is valid",
	})
}

// extractConfigSection extracts section name from path.
func extractConfigSection(path string) string {
	prefix := "/api/v1/config/"
	if after, ok := strings.CutPrefix(path, prefix); ok {
		section := after
		// Remove trailing slash if any
		section = strings.TrimSuffix(section, "/")
		return section
	}
	return ""
}
