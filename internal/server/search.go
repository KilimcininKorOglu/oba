package server

import (
	"time"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// encodable is the value of a control.
type encodable interface {
	Encode() ([]byte, error)
}

// addControl sends a control with the last response of the search.
func (r *SearchResult) addControl(oid string, value encodable) {
	encoded, err := value.Encode()
	if err != nil {
		*r = *refuseSearch(ldap.ResultOther, "the server could not encode a control")
		return
	}
	r.controls = append(r.controls, ldap.Control{OID: oid, Value: encoded})
}

func refuseSearch(code ldap.ResultCode, message string) *SearchResult {
	return &SearchResult{OperationResult: OperationResult{ResultCode: code, DiagnosticMessage: message}}
}

// searchControls are the controls of a search request, nil when absent.
type searchControls struct {
	persistent *PersistentSearchControl
	page       *PagedResultsControl
	sort       *ldap.Sort
	sync       *SyncControl
}

// readSearchControls reads the controls of a request. It returns a refusal for a
// control with a wrong value and for critical ones that do not work together.
func (c *Connection) readSearchControls(req *ldap.SearchRequest, controls []ldap.Control) (found searchControls, refusal *SearchResult) {
	var err error
	if found.persistent, err = FindPersistentSearchControl(controls); err != nil {
		return found, refuseSearch(ldap.ResultProtocolError, "invalid persistent search control")
	}
	if found.page, err = FindPagedResultsControl(controls); err != nil {
		return found, refuseSearch(ldap.ResultProtocolError, "invalid paged results control")
	}
	if found.sort, err = FindSortControl(controls); err != nil {
		return found, refuseSearch(ldap.ResultProtocolError, "invalid sort control")
	}
	if found.sync, err = FindSyncControl(controls); err != nil {
		return found, refuseSearch(ldap.ResultProtocolError, "invalid sync request control")
	}
	if found.sync != nil {
		refusal = c.checkSync(&found, req)
	}
	if found.sync == nil && found.persistent != nil {
		refusal = c.checkPersistent(&found)
	}
	return found, refusal
}

// checkPersistent refuses critical controls that a persistent search cannot
// follow. Without a handler for it, the control is ignored.
func (c *Connection) checkPersistent(found *searchControls) *SearchResult {
	switch {
	case c.persistentSearchHandler == nil && found.persistent.Criticality:
		return refuseSearch(ldap.ResultUnavailableCriticalExtension, "persistent search not supported")
	case c.persistentSearchHandler == nil:
		found.persistent = nil
	case found.page != nil && found.page.Criticality:
		return refuseSearch(ldap.ResultUnavailableCriticalExtension, "a persistent search has no pages")
	case found.sort != nil && found.sort.Critical:
		return refuseSearch(ldap.ResultUnavailableCriticalExtension, "a persistent search has no order")
	}
	return nil
}

// handleSearch handles a search request.
func (c *Connection) handleSearch(msg *request) *ldap.LDAPMessage {
	start := time.Now()

	req, err := ldap.ParseSearchRequest(msg.Operation.Data)
	if err != nil {
		c.logger.Warn("search request parse error",
			"error", err.Error(),
			"message_id", msg.MessageID)
		return msg.refuse(ldap.ResultProtocolError, "invalid search request")
	}
	req.Options = msg.options

	c.logger.Debug("search request",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"size_limit", req.SizeLimit,
		"time_limit", req.TimeLimit,
		"message_id", msg.MessageID)

	controls, result := c.readSearchControls(req, msg.Controls)
	req.Sort = controls.sort
	switch {
	case result != nil:
	case controls.sync != nil:
		c.startSync(msg, req, controls.sync)
		return nil // The same as for a persistent search
	case controls.persistent != nil:
		c.startPersistentSearch(msg, req, controls.persistent)
		return nil // The search sends its own responses.
	case controls.page != nil:
		result = c.searchPage(msg, req, controls.page)
	default:
		result = c.handler.HandleSearch(msg.ctx, c, req)
	}

	if err := c.sendFound(msg, result); err != nil {
		c.logger.Info("search ended early",
			"base_dn", req.BaseObject,
			"reason", err.Error(),
			"duration_ms", time.Since(start).Milliseconds())
		return nil
	}
	c.logSearch(req, result, time.Since(start))
	result.addSortResult(result.Sorted)
	done := msg.result(&result.OperationResult)
	if done != nil {
		done.Controls = result.controls
	}
	return done
}

func (c *Connection) logSearch(req *ldap.SearchRequest, result *SearchResult, duration time.Duration) {
	if result.ResultCode == ldap.ResultSuccess {
		c.logger.Info("search completed",
			"base_dn", req.BaseObject,
			"scope", req.Scope.String(),
			"results", len(result.Entries),
			"duration_ms", duration.Milliseconds())
		return
	}
	c.logger.Warn("search failed",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"result_code", result.ResultCode.String(),
		"error", result.DiagnosticMessage,
		"duration_ms", duration.Milliseconds())
}

// startPersistentSearch lets a persistent search run beside the worker.
func (c *Connection) startPersistentSearch(msg *request, req *ldap.SearchRequest, ctrl *PersistentSearchControl) {
	c.logger.Info("starting persistent search",
		"base_dn", req.BaseObject,
		"scope", req.Scope.String(),
		"changes_only", ctrl.ChangesOnly,
		"message_id", msg.MessageID)
	msg.detached = true
	c.persistent.Go(func() {
		defer c.requests.finish(msg)
		c.persistentSearchHandler.Handle(c, msg, req, ctrl)
	})
}

// sendFound sends the entries and references of a search. It returns an error when
// the search was stopped or the connection has ended.
func (c *Connection) sendFound(msg *request, result *SearchResult) error {
	for _, entry := range result.Entries {
		if err := c.send(msg, c.createSearchEntryResponse(msg.MessageID, entry)); err != nil {
			return err
		}
	}
	for _, uris := range result.References {
		if err := c.send(msg, createReferenceResponse(msg.MessageID, uris)); err != nil {
			return err
		}
	}
	return msg.ctx.Err()
}
