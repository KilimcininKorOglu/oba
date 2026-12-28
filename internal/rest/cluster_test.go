package rest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

// memberStatus is the state of server 2 in a cluster of three.
func memberStatus(leader uint64) func() replica.Status {
	return func() replica.Status {
		return replica.Status{
			Status: consensus.Status{
				ID: 2, Term: 5, Leader: leader, Commit: 9,
				Members: consensus.Members{
					{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}, {ID: 3, Addr: "three.example.com:4445"},
				},
			},
			Applied: 9,
		}
	}
}

// docs/cluster-design.md, Reads: a load balancer can use every server that is in
// contact with the majority, and not only the leader.
func TestReadyFollowsTheContactToTheCluster(t *testing.T) {
	s := newAccessTestServer(t)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	for name, tt := range map[string]struct {
		leader uint64
		status int
	}{
		"follower": {1, http.StatusOK},
		"leader":   {2, http.StatusOK},
		"cut off":  {0, http.StatusServiceUnavailable},
	} {
		s.SetClusterStatus(memberStatus(tt.leader))
		status, _ := anonymous.send(http.MethodGet, "/api/v1/cluster/ready", "")
		testutil.Equal(t, name+": ready", status, tt.status)
		status, _ = root.send(http.MethodGet, "/api/v1/cluster/leader", "")
		testutil.Equal(t, name+": leader", status, tt.status)
		status, _ = anonymous.send(http.MethodGet, "/api/v1/cluster/health", "")
		testutil.Equal(t, name+": health", status, http.StatusOK)
	}
}

func TestClusterStatusNamesLeaderAndMembers(t *testing.T) {
	s := newAccessTestServer(t)
	s.SetClusterStatus(memberStatus(3))
	status := requestsOf(t, s, cookieTestRootDN).decode(http.MethodGet, "/api/v1/cluster/status", "")
	testutil.Equal(t, "enabled", status["enabled"], any(true))
	testutil.Equal(t, "leader", status["leaderAddr"], any("three.example.com:4445"))
	peers, ok := status["peers"].([]any)
	testutil.Equal(t, "three members", ok && len(peers) == 3, true)
}

// A server without other members is no cluster for a client, although it runs the
// same code.
func TestSingleServerIsNoCluster(t *testing.T) {
	h := newCookieTestHandlers(t)
	status, enabled := h.cluster()
	testutil.Equal(t, "is a cluster", enabled, false)
	testutil.Equal(t, "ID", status.ID, 1)

	for ready, code := range map[bool]int{true: http.StatusOK, false: http.StatusServiceUnavailable} {
		status.Ready = ready
		h.SetClusterStatus(func() replica.Status { return status })
		rec := httptest.NewRecorder()
		h.HandleClusterReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/cluster/ready", nil))
		testutil.Equal(t, fmt.Sprintf("status of a server with ready=%v", ready), rec.Code, code)
	}
}

// failingStore is the store of a server that reaches no majority.
type failingStore struct{ err error }

func (failingStore) Value() ([]byte, error)                       { return nil, nil }
func (failingStore) SoleServer() uint64                           { return 0 }
func (s failingStore) Replace(func([]byte) ([]byte, error)) error { return s.err }
func (s failingStore) Handle(value.Handler) func([]byte) error {
	return func([]byte) error { return s.err }
}

// docs/cluster-design.md, Writes on Every Server: without a leader the client gets
// 503, and nothing is different.
func TestSettingsWithoutMajorityAreRefused(t *testing.T) {
	for err, code := range map[error]string{replica.ErrUnavailable: `"unavailable"`, replica.ErrUnknown: `"result_unknown"`} {
		a := newAdminTest(t)
		rules := testutil.Must(acl.NewManager(&acl.ManagerConfig{FilePath: a.aclFile}))(t)
		testutil.NoError(t, rules.Attach(failingStore{err}))
		settings := config.NewConfigManager(testutil.Must(config.LoadConfig(a.configFile))(t), a.configFile)
		testutil.NoError(t, settings.Attach(failingStore{err}))
		a.SetACLManager(rules)
		a.SetConfigManager(settings)
		before := a.settings()
		for _, tt := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/v1/acl/rules", validRuleBody},
			{http.MethodPatch, "/api/v1/config/logging", `{"level":"debug"}`},
		} {
			status, body := a.root.send(tt.method, tt.path, tt.body)
			testutil.Equal(t, tt.path+" "+body, status, http.StatusServiceUnavailable)
			testutil.Equal(t, body+" names "+code, strings.Contains(body, code), true)
		}
		a.checkUnchanged(before)
	}
}

func TestAddBelowMissingParentIsRefused(t *testing.T) {
	root := requestsOf(t, newAccessTestServer(t), cookieTestRootDN)
	const dn = "ou=team,ou=none,dc=example,dc=com"
	status, body := root.send(http.MethodPost, "/api/v1/entries",
		`{"dn":"`+dn+`","attributes":{"objectclass":["organizationalUnit"],"ou":["team"]}}`)
	testutil.Equal(t, "add "+body, status, http.StatusNotFound)
	testutil.Equal(t, "names the parent", strings.Contains(body, `"parent_not_found"`), true)
	status, _ = root.send(http.MethodGet, entryPath(dn), "")
	testutil.Equal(t, "the entry", status, http.StatusNotFound)
}
