package rest

import (
	"context"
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

// fakeCluster has a fixed state and keeps the changes that it gets.
type fakeCluster struct {
	status  replica.Status
	err     error // The answer to a change
	changes []string
}

func (f *fakeCluster) Status() replica.Status { return f.status }

func (f *fakeCluster) AddMember(_ context.Context, id uint64, addr string) error {
	f.changes = append(f.changes, fmt.Sprintf("add %d %s", id, addr))
	return f.err
}

func (f *fakeCluster) RemoveMember(_ context.Context, id uint64) error {
	f.changes = append(f.changes, fmt.Sprintf("remove %d", id))
	return f.err
}

// newFakeCluster has the state of server 2 in a cluster of three.
func newFakeCluster(leader uint64) *fakeCluster {
	return &fakeCluster{status: replica.Status{
		Status: consensus.Status{
			ID: 2, Term: 5, Leader: leader, Commit: 9,
			Members: consensus.Members{
				{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}, {ID: 3, Addr: "three.example.com:4445"},
			},
		},
		Applied: 9,
	}}
}

// docs/cluster-design.md, promise 6: members join and leave while the system
// runs. Who can add a server gets all data, so it is only for the administrator.
func TestMembersChangeOnlyByTheAdministrator(t *testing.T) {
	s, members := newAccessTestServer(t), newFakeCluster(1)
	s.SetCluster(members)
	root, alice, anonymous := requestsOf(t, s, cookieTestRootDN), requestsOf(t, s, bulkTestDN), &accessTest{t: t, server: s}
	const path, body = "/api/v1/cluster/members/4", `{"address":"four.example.com:4445"}`
	for _, tt := range []struct {
		client             *accessTest
		method, path, body string
		status             int
	}{
		{alice, http.MethodPut, path, body, http.StatusForbidden},
		{alice, http.MethodDelete, path, "", http.StatusForbidden},
		{anonymous, http.MethodPut, path, body, http.StatusUnauthorized},
		{anonymous, http.MethodDelete, path, "", http.StatusUnauthorized},
		{root, http.MethodPut, path, `{"address":":4445"}`, http.StatusBadRequest},
		{root, http.MethodPut, path, `{}`, http.StatusBadRequest},
		{root, http.MethodPut, path, `{`, http.StatusBadRequest},
		{root, http.MethodPut, "/api/v1/cluster/members/0", body, http.StatusBadRequest},
		{root, http.MethodPut, "/api/v1/cluster/members/-4", body, http.StatusBadRequest},
		{root, http.MethodDelete, "/api/v1/cluster/members/four", "", http.StatusBadRequest},
	} {
		status, answer := tt.client.send(tt.method, tt.path, tt.body)
		testutil.Equal(t, tt.method+" "+tt.path+" "+tt.body+": "+answer, status, tt.status)
	}
	testutil.Equal(t, "changes", len(members.changes), 0)

	for err, want := range map[error]int{
		nil: http.StatusOK, replica.ErrMemberRefused: http.StatusConflict,
		replica.ErrUnavailable: http.StatusServiceUnavailable, replica.ErrUnknown: http.StatusServiceUnavailable,
	} {
		members.changes, members.err = nil, err
		status, answer := root.send(http.MethodPut, path, body)
		testutil.Equal(t, fmt.Sprintf("add with %v: %s", err, answer), status, want)
		status, answer = root.send(http.MethodDelete, path, "")
		testutil.Equal(t, fmt.Sprintf("remove with %v: %s", err, answer), status, want)
		testutil.Equal(t, "changes", strings.Join(members.changes, ", "), "add 4 four.example.com:4445, remove 4")
	}
}

// docs/cluster-design.md, Reads: a load balancer can use every server that is in
// contact with the majority, and not only the leader.
func TestReadyFollowsTheContactToTheCluster(t *testing.T) {
	s := newAccessTestServer(t)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	for name, tt := range map[string]struct {
		leader       uint64
		current      bool
		ready, leads int
	}{
		"follower":         {1, true, http.StatusOK, http.StatusOK},
		"leader":           {2, true, http.StatusOK, http.StatusOK},
		"without the data": {1, false, http.StatusServiceUnavailable, http.StatusOK},
		"without a leader": {0, false, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
	} {
		members := newFakeCluster(tt.leader)
		members.status.Current = tt.current
		s.SetCluster(members)
		status, _ := anonymous.send(http.MethodGet, "/api/v1/cluster/ready", "")
		testutil.Equal(t, name+": ready", status, tt.ready)
		status, _ = root.send(http.MethodGet, "/api/v1/cluster/leader", "")
		testutil.Equal(t, name+": leader", status, tt.leads)
		status, _ = anonymous.send(http.MethodGet, "/api/v1/cluster/health", "")
		testutil.Equal(t, name+": health", status, http.StatusOK)
	}
}

func TestClusterStatusNamesLeaderAndMembers(t *testing.T) {
	s := newAccessTestServer(t)
	s.SetCluster(newFakeCluster(3))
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
		h.SetCluster(&fakeCluster{status: status})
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
