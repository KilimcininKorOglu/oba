package rest

import (
	"net/http"

	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// SetClusterStatus sets the source of the cluster endpoints.
func (h *Handlers) SetClusterStatus(status func() replica.Status) { h.clusterStatus = status }

// cluster returns the state of this server in its cluster. The second result is
// false for a server without other members.
func (h *Handlers) cluster() (replica.Status, bool) {
	if h.clusterStatus == nil {
		return replica.Status{Ready: true}, false
	}
	status := h.clusterStatus()
	return status, len(status.Members) != 1 || status.Members[0].ID != status.ID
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
// takes writes, or a member that knows the leader.
func (h *Handlers) HandleClusterReady(w http.ResponseWriter, r *http.Request) {
	status, enabled := h.cluster()
	if !enabled {
		writeReady(w, status.Ready, map[string]any{"mode": "standalone"})
		return
	}
	writeReady(w, status.Leader != 0, map[string]any{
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
