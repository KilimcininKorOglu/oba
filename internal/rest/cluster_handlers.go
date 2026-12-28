package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// membersPath is the path of the members, which end with their ID.
const membersPath = "/api/v1/cluster/members"

// Cluster is what the handlers use of the servers that hold the same data.
type Cluster interface {
	Status() replica.Status
	AddMember(ctx context.Context, id uint64, addr string) error
	RemoveMember(ctx context.Context, id uint64) error
}

// SetCluster sets the source of the cluster endpoints.
func (h *Handlers) SetCluster(members Cluster) { h.members = members }

// cluster returns the state of this server in its cluster. The second result is
// false for a server without other members.
func (h *Handlers) cluster() (replica.Status, bool) {
	if h.members == nil {
		return replica.Status{Ready: true}, false
	}
	status := h.members.Status()
	return status, len(status.Members) != 1 || status.Members[0].ID != status.ID
}

// HandlePutMember handles PUT /api/v1/cluster/members/{id}. It adds a server to
// the cluster, or changes the address of a member. The same request can come
// again without harm.
func (h *Handlers) HandlePutMember(w http.ResponseWriter, r *http.Request) {
	id, ok := h.memberID(w, r)
	if !ok {
		return
	}
	var body struct {
		Address string `json:"address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if err := config.ValidateMemberAddress(body.Address); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_address", err.Error())
		return
	}
	if err := h.members.AddMember(r.Context(), id, body.Address); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	h.auditLog(r, "cluster member added", "id", id, "address", body.Address)
	writeJSON(w, http.StatusOK, map[string]any{"message": "member added", "id": id, "address": body.Address})
}

// HandleDeleteMember handles DELETE /api/v1/cluster/members/{id}
func (h *Handlers) HandleDeleteMember(w http.ResponseWriter, r *http.Request) {
	id, ok := h.memberID(w, r)
	if !ok {
		return
	}
	if err := h.members.RemoveMember(r.Context(), id); err != nil {
		status, code, msg := mapBackendError(err)
		writeError(w, status, code, msg)
		return
	}
	h.auditLog(r, "cluster member removed", "id", id)
	writeJSON(w, http.StatusOK, map[string]any{"message": "member removed", "id": id})
}

// memberID returns the ID in the path. For an invalid one it answers the request.
func (h *Handlers) memberID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	h.requestCount.Add(1)
	id, err := strconv.ParseUint(extractPathParam(r.URL.Path, membersPath+"/"), 10, 64)
	switch {
	case err != nil || id == 0:
		writeError(w, http.StatusBadRequest, "invalid_member_id", "the member ID must be a positive number")
	case h.members == nil:
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the server has no replicated store")
	default:
		return id, true
	}
	return 0, false
}

// HandleClusterStatus handles GET /api/v1/cluster/status
func (h *Handlers) HandleClusterStatus(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	status, enabled := h.cluster()
	if !enabled {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "mode": "standalone"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":     true,
		"mode":        "cluster",
		"nodeId":      status.ID,
		"state":       status.Role.String(),
		"term":        status.Term,
		"leaderId":    status.Leader,
		"leaderAddr":  leaderAddr(status),
		"commitIndex": status.Commit,
		"lastApplied": status.Applied,
		"peers":       status.Members,
	})
}

func leaderAddr(status replica.Status) string {
	leader, known := status.Members.Find(status.Leader)
	if !known {
		return ""
	}
	return leader.Addr
}

// HandleClusterHealth handles GET /api/v1/cluster/health
// It answers 200 while the process runs, also on a server that knows no leader.
func (h *Handlers) HandleClusterHealth(w http.ResponseWriter, r *http.Request) {
	status, enabled := h.cluster()
	if !enabled {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "mode": "standalone"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"mode":     "cluster",
		"nodeId":   status.ID,
		"state":    status.Role.String(),
		"isLeader": status.Leader == status.ID,
		"leaderId": status.Leader,
	})
}

// HandleClusterReady handles GET /api/v1/cluster/ready
// It answers 200 while a load balancer can use this server: a single server that
// takes writes, or a member with contact to the leader and data that is up to date.
func (h *Handlers) HandleClusterReady(w http.ResponseWriter, r *http.Request) {
	status, enabled := h.cluster()
	if !enabled {
		writeReady(w, status.Ready, map[string]any{"mode": "standalone"})
		return
	}
	writeReady(w, status.Current, map[string]any{
		"mode":        "cluster",
		"nodeId":      status.ID,
		"state":       status.Role.String(),
		"isLeader":    status.Leader == status.ID,
		"leaderId":    status.Leader,
		"commitIndex": status.Commit,
		"lastApplied": status.Applied,
		"caughtUp":    status.Applied >= status.Commit,
	})
}

func writeReady(w http.ResponseWriter, ready bool, answer map[string]any) {
	answer["ready"], answer["status"] = ready, "ok"
	code := http.StatusOK
	if !ready {
		answer["status"], code = "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, code, answer)
}

// HandleClusterLeader handles GET /api/v1/cluster/leader
func (h *Handlers) HandleClusterLeader(w http.ResponseWriter, r *http.Request) {
	h.requestCount.Add(1)

	status, enabled := h.cluster()
	if !enabled {
		writeError(w, http.StatusBadRequest, "not_cluster_mode", "server is not in cluster mode")
		return
	}
	if status.Leader == 0 {
		writeError(w, http.StatusServiceUnavailable, "no_leader", "no leader elected")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"leaderId":   status.Leader,
		"leaderAddr": leaderAddr(status),
		"isLeader":   status.Leader == status.ID,
	})
}
