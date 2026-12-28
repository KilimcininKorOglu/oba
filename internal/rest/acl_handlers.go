package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/raft"
)

// ACLRuleJSON represents an ACL rule in JSON format.
type ACLRuleJSON struct {
	Target     string   `json:"target"`
	Subject    string   `json:"subject"`
	Scope      string   `json:"scope"`
	Rights     []string `json:"rights"`
	Attributes []string `json:"attributes,omitempty"`
	Deny       bool     `json:"deny"`
}

// ACLConfigJSON represents ACL configuration in JSON format.
type ACLConfigJSON struct {
	DefaultPolicy string        `json:"defaultPolicy"`
	Rules         []ACLRuleJSON `json:"rules"`
	Stats         *ACLStatsJSON `json:"stats,omitempty"`
}

// ACLStatsJSON represents ACL statistics.
type ACLStatsJSON struct {
	RuleCount   int       `json:"ruleCount"`
	LastReload  time.Time `json:"lastReload"`
	ReloadCount uint64    `json:"reloadCount"`
	FilePath    string    `json:"filePath,omitempty"`
}

// HandleGetACL handles GET /api/v1/acl
func (h *Handlers) HandleGetACL(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	config := h.aclManager.GetConfig()
	stats := h.aclManager.Stats()

	response := ACLConfigJSON{
		DefaultPolicy: config.DefaultPolicy,
		Rules:         aclRulesToJSON(config.Rules),
		Stats: &ACLStatsJSON{
			RuleCount:   stats.RuleCount,
			LastReload:  stats.LastReload,
			ReloadCount: stats.ReloadCount,
			FilePath:    stats.FilePath,
		},
	}

	writeJSON(w, http.StatusOK, response)
}

// HandleGetACLRules handles GET /api/v1/acl/rules
func (h *Handlers) HandleGetACLRules(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	rules := h.aclManager.GetRules()
	writeJSON(w, http.StatusOK, map[string]any{
		"rules": aclRulesToJSON(rules),
		"count": len(rules),
	})
}

// HandleGetACLRule handles GET /api/v1/acl/rules/{index}
func (h *Handlers) HandleGetACLRule(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	indexStr := extractPathParam(r.URL.Path, "/api/v1/acl/rules/")
	index, err := strconv.Atoi(indexStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_index", "invalid rule index")
		return
	}

	rule, err := h.aclManager.GetRule(index)
	if err != nil {
		writeError(w, http.StatusNotFound, "rule_not_found", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, aclRuleToJSON(rule))
}

// HandleAddACLRule handles POST /api/v1/acl/rules
func (h *Handlers) HandleAddACLRule(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	var req struct {
		Rule  ACLRuleJSON `json:"rule"`
		Index int         `json:"index"`
	}
	req.Index = -1

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	rule, err := jsonToACLRule(&req.Rule)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}

	if h.changeACL(w, acl.InsertRule(rule, req.Index), http.StatusCreated, "rule added", map[string]any{"rule": aclRuleToJSON(rule)}) {
		h.auditLog(r, "ACL rule added", "target", rule.Target, "subject", rule.Subject)
	}
}

// changeACL makes the edit and answers the request. It tells if the rules
// changed. A cluster writes the new rules to its Raft log, and a single server
// writes them to its ACL file.
func (h *Handlers) changeACL(w http.ResponseWriter, edit acl.Edit, status int, message string, answer map[string]any) bool {
	if h.clusterBackend == nil {
		if err := h.aclManager.Change(edit); err != nil {
			h.refuseACLChange(w, err)
			return false
		}
		answer["message"] = message
		h.writeSaved(w, status, answer, h.aclManager.SaveChange())
		return true
	}

	err := h.clusterBackend.ProposeACL(func() (*raft.ACLCommand, error) { return h.aclManager.Proposal(edit) })
	if err != nil {
		h.refuseACLChange(w, err)
		return false
	}
	answer["message"], answer["replicated"] = message+" and replicated", true
	writeJSON(w, status, answer)
	return true
}

func (h *Handlers) refuseACLChange(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, acl.ErrInvalidChange):
		writeError(w, http.StatusBadRequest, "change_failed", err.Error())
	case errors.Is(err, raft.ErrNotLeader):
		writeError(w, http.StatusServiceUnavailable, "not_leader",
			"not leader, redirect to: "+h.clusterBackend.LeaderAddr())
	case errors.Is(err, raft.ErrLeaderNotReady):
		writeError(w, http.StatusServiceUnavailable, "leader_not_ready", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "replication_failed", err.Error())
	}
}

// ruleIndex returns the index in the path of an existing rule. For any other
// index it answers the request.
func (h *Handlers) ruleIndex(w http.ResponseWriter, r *http.Request) (int, bool) {
	index, err := strconv.Atoi(extractPathParam(r.URL.Path, "/api/v1/acl/rules/"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_index", "invalid rule index")
		return 0, false
	}
	if _, err := h.aclManager.GetRule(index); err != nil {
		writeError(w, http.StatusNotFound, "rule_not_found", err.Error())
		return 0, false
	}
	return index, true
}

// HandleUpdateACLRule handles PUT /api/v1/acl/rules/{index}
func (h *Handlers) HandleUpdateACLRule(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	index, ok := h.ruleIndex(w, r)
	if !ok {
		return
	}

	var req ACLRuleJSON
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	rule, err := jsonToACLRule(&req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}

	if h.changeACL(w, acl.ReplaceRule(index, rule), http.StatusOK, "rule updated", map[string]any{"rule": aclRuleToJSON(rule)}) {
		h.auditLog(r, "ACL rule updated", "index", index, "target", rule.Target, "subject", rule.Subject)
	}
}

// HandleDeleteACLRule handles DELETE /api/v1/acl/rules/{index}
func (h *Handlers) HandleDeleteACLRule(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	index, ok := h.ruleIndex(w, r)
	if !ok {
		return
	}

	if h.changeACL(w, acl.RemoveRule(index), http.StatusOK, "rule deleted", map[string]any{}) {
		h.auditLog(r, "ACL rule deleted", "index", index)
	}
}

// HandleSetDefaultPolicy handles PUT /api/v1/acl/default
func (h *Handlers) HandleSetDefaultPolicy(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	var req struct {
		Policy string `json:"policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	if err := acl.ValidatePolicy(req.Policy); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_policy", err.Error())
		return
	}

	if h.changeACL(w, acl.ReplacePolicy(req.Policy), http.StatusOK, "default policy updated", map[string]any{"policy": req.Policy}) {
		h.auditLog(r, "ACL default policy changed", "policy", req.Policy)
	}
}

// HandleReloadACL handles POST /api/v1/acl/reload
func (h *Handlers) HandleReloadACL(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	if !h.aclManager.IsFileMode() {
		writeError(w, http.StatusBadRequest, "reload_not_supported", "ACL reload requires file-based configuration")
		return
	}

	if err := h.aclManager.Reload(); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, acl.ErrReplicatedRules) {
			status = http.StatusConflict
		}
		writeError(w, status, "reload_failed", err.Error())
		return
	}

	stats := h.aclManager.Stats()
	h.auditLog(r, "ACL reloaded", "ruleCount", stats.RuleCount)
	writeJSON(w, http.StatusOK, map[string]any{
		"message":     "ACL reloaded",
		"ruleCount":   stats.RuleCount,
		"reloadCount": stats.ReloadCount,
	})
}

// HandleSaveACL handles POST /api/v1/acl/save
func (h *Handlers) HandleSaveACL(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	if h.aclManager == nil {
		writeError(w, http.StatusServiceUnavailable, "acl_not_configured", "ACL manager not configured")
		return
	}

	if !h.aclManager.IsFileMode() {
		writeError(w, http.StatusBadRequest, "save_not_supported", "ACL save requires file-based configuration")
		return
	}

	if err := h.aclManager.SaveToFile(); err != nil {
		writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
		return
	}

	h.auditLog(r, "ACL saved to file", "filePath", h.aclManager.FilePath())
	writeJSON(w, http.StatusOK, map[string]string{
		"message":  "ACL saved",
		"filePath": h.aclManager.FilePath(),
	})
}

// HandleValidateACL handles POST /api/v1/acl/validate
func (h *Handlers) HandleValidateACL(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	var req ACLConfigJSON
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}

	config := acl.NewConfig()
	config.SetDefaultPolicy(req.DefaultPolicy)

	var errors []string
	for i, ruleJSON := range req.Rules {
		rule, err := jsonToACLRule(&ruleJSON)
		if err != nil {
			errors = append(errors, "rule "+strconv.Itoa(i)+": "+err.Error())
			continue
		}
		config.AddRule(rule)
	}

	if validationErrs := acl.ValidateConfig(config); len(validationErrs) > 0 {
		for _, e := range validationErrs {
			errors = append(errors, e.Error())
		}
	}

	if len(errors) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid":  false,
			"errors": errors,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":   true,
		"message": "ACL configuration is valid",
	})
}

// aclRulesToJSON converts ACL rules to JSON format.
func aclRulesToJSON(rules []*acl.ACL) []ACLRuleJSON {
	result := make([]ACLRuleJSON, len(rules))
	for i, rule := range rules {
		result[i] = *aclRuleToJSON(rule)
	}
	return result
}

// aclRuleToJSON converts a single ACL rule to JSON format.
func aclRuleToJSON(rule *acl.ACL) *ACLRuleJSON {
	return &ACLRuleJSON{
		Target:     rule.Target,
		Subject:    rule.Subject,
		Scope:      rule.Scope.String(),
		Rights:     rightsToStrings(rule.Rights),
		Attributes: rule.Attributes,
		Deny:       rule.Deny,
	}
}

// jsonToACLRule converts JSON to ACL rule.
func jsonToACLRule(j *ACLRuleJSON) (*acl.ACL, error) {
	rights, err := acl.ParseRights(j.Rights)
	if err != nil {
		return nil, err
	}

	rule := acl.NewACL(j.Target, j.Subject, rights)

	if j.Scope != "" {
		scope, err := acl.ParseScope(j.Scope)
		if err != nil {
			return nil, err
		}
		rule.WithScope(scope)
	}

	if len(j.Attributes) > 0 {
		rule.WithAttributes(j.Attributes...)
	}

	rule.WithDeny(j.Deny)

	return rule, acl.ValidateRule(rule)
}

// rightsToStrings converts Right flags to string slice.
func rightsToStrings(r acl.Right) []string {
	if r == acl.All {
		return []string{"all"}
	}

	var rights []string
	if r.Has(acl.Read) {
		rights = append(rights, "read")
	}
	if r.Has(acl.Write) {
		rights = append(rights, "write")
	}
	if r.Has(acl.Add) {
		rights = append(rights, "add")
	}
	if r.Has(acl.Delete) {
		rights = append(rights, "delete")
	}
	if r.Has(acl.Search) {
		rights = append(rights, "search")
	}
	if r.Has(acl.Compare) {
		rights = append(rights, "compare")
	}
	return rights
}

// extractPathParam extracts a path parameter after the given prefix.
func extractPathParam(path, prefix string) string {
	if after, ok := strings.CutPrefix(path, prefix); ok {
		return after
	}
	return ""
}
