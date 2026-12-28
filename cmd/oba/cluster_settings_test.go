package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// restCluster is a cluster of three nodes with a REST API.
type restCluster struct {
	t       *testing.T
	dir     string
	peers   []config.PeerConfig
	servers []*LDAPServer
}

func (c *restCluster) restart() {
	c.t.Helper()
	stopCluster(c.t, c.servers)
	c.servers = startCluster(c.t, c.dir, c.peers)
}

// startRESTCluster starts a cluster whose Raft log already holds the commands.
func startRESTCluster(t *testing.T, stored ...*raft.Command) *restCluster {
	t.Helper()
	var peers []config.PeerConfig
	for id := range 3 {
		peers = append(peers, config.PeerConfig{ID: uint64(id) + 1, Addr: freeAddr(t)})
	}
	c := &restCluster{t: t, dir: filepath.Join(t.TempDir(), "nodes"), peers: peers}
	for _, peer := range peers {
		storeCommands(t, filepath.Join(c.dir, strconv.FormatUint(peer.ID, 10), "raft"), stored)
	}
	c.servers = startCluster(t, c.dir, peers)
	t.Cleanup(func() { stopCluster(t, c.servers) })
	// The other nodes learn of a new leader from its first message.
	waitFor(t, "every node knows the leader", func() bool {
		id := c.leader().config.Cluster.NodeID
		for _, srv := range c.servers {
			if srv.clusterBackend.LeaderID() != id {
				return false
			}
		}
		return true
	})
	return c
}

// storeCommands writes the commands to the Raft log in dir.
func storeCommands(t *testing.T, dir string, commands []*raft.Command) {
	t.Helper()
	log := testutil.Must(raft.NewRaftLogWithDir(dir))(t)
	defer testutil.Close(t, log)
	for i, command := range commands {
		data := testutil.Must(command.Serialize())(t)
		testutil.NoError(t, log.Append(&raft.LogEntry{Index: uint64(i) + 1, Term: 1, Type: raft.LogEntryCommand, Command: data}))
	}
}

func (c *restCluster) send(srv *LDAPServer, method, path, body string) (int, string) {
	c.t.Helper()
	req := testutil.Must(http.NewRequest(method, "http://"+srv.config.REST.Address+"/api/v1"+path, strings.NewReader(body)))(c.t)
	req.SetBasicAuth(rootDN, rootPW)
	resp := testutil.Must(http.DefaultClient.Do(req))(c.t)
	defer testutil.Close(c.t, resp.Body)
	return resp.StatusCode, string(testutil.Must(io.ReadAll(resp.Body))(c.t))
}

func (c *restCluster) leader() *LDAPServer {
	c.t.Helper()
	var leader *LDAPServer
	waitFor(c.t, "a leader", func() bool {
		for _, srv := range c.servers {
			if srv.clusterBackend.IsLeader() {
				leader = srv
			}
		}
		return leader != nil
	})
	return leader
}

// settings returns the rules, the default policy and the log settings of a node.
func (c *restCluster) settings(srv *LDAPServer) string {
	c.t.Helper()
	_, rules := c.send(srv, http.MethodGet, "/acl/rules", "")
	_, logs := c.send(srv, http.MethodGet, "/config/logging", "")
	return rules + srv.aclManager.GetDefaultPolicy() + logs
}

// waitForSettings waits until every node has the settings of the leader.
func (c *restCluster) waitForSettings() string {
	c.t.Helper()
	want := c.settings(c.leader())
	waitFor(c.t, "all nodes have the settings "+want, func() bool {
		for _, srv := range c.servers {
			if c.settings(srv) != want {
				return false
			}
		}
		return true
	})
	return want
}

const clusterRule = `{"target":"*","subject":%q,"rights":["read"]}`

func TestClusterReplicatesSettings(t *testing.T) {
	c := startRESTCluster(t)
	for _, tt := range []struct{ method, path, body, want string }{
		{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "self") + `}`, `"subject":"self"`},
		{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "anonymous") + `,"index":0}`, `"count":3`},
		{http.MethodPut, "/acl/rules/2", fmt.Sprintf(clusterRule, "*"), `"subject":"*"`},
		{http.MethodDelete, "/acl/rules/0", "", `"count":2`},
		{http.MethodPut, "/acl/default", `{"policy":"allow"}`, "allow"},
		{http.MethodPatch, "/config/logging", `{"level":"warn"}`, `"level":"warn"`},
	} {
		status, body := c.send(c.leader(), tt.method, tt.path, tt.body)
		if status/100 != 2 {
			t.Fatalf("%s %s = %d %s", tt.method, tt.path, status, body)
		}
		if settings := c.waitForSettings(); !strings.Contains(settings, tt.want) {
			t.Errorf("settings after %s %s = %s, want %s", tt.method, tt.path, settings, tt.want)
		}
	}
}

// Every node must hold each change of an entry, also a move, which deletes the
// old name and adds the new one.
func TestClusterReplicatesEntryChanges(t *testing.T) {
	c := startRESTCluster(t)
	sameEntries(t, c.servers, clusterBaseDNs)
	const oldDN, newDN = "uid=moved," + clusterUsers, "uid=renamed," + clusterUsers
	addClusterUser(t, c.servers, "moved")
	id := sameEntries(t, c.servers, []string{oldDN})[oldDN]

	path := "/entries/" + url.PathEscape(oldDN)
	status, body := c.send(c.leader(), http.MethodPatch, path,
		`{"changes":[{"operation":"replace","attribute":"description","values":["changed"]}]}`)
	testutil.Equal(t, "modify: "+body, status, http.StatusOK)
	status, body = c.send(c.leader(), http.MethodPost, path+"/move", `{"newRDN":"uid=renamed","deleteOldRDN":true}`)
	testutil.Equal(t, "move: "+body, status, http.StatusOK)
	testutil.Equal(t, "ID after the move", sameEntries(t, c.servers, []string{newDN})[newDN], id)
	for _, srv := range c.servers {
		status, _ := c.send(srv, http.MethodGet, path, "")
		testutil.Equal(t, "the old name", status, http.StatusNotFound)
		_, body := c.send(srv, http.MethodGet, "/entries/"+url.PathEscape(newDN), "")
		testutil.Equal(t, "the new name keeps the change: "+body, strings.Contains(body, `"changed"`), true)
	}

	status, body = c.send(c.leader(), http.MethodDelete, "/entries/"+url.PathEscape(newDN), "")
	testutil.Equal(t, "delete: "+body, status, http.StatusNoContent)
	waitFor(t, "every node deletes the entry", func() bool {
		for _, srv := range c.servers {
			if len(entryIDs(srv, []string{newDN})) > 0 {
				return false
			}
		}
		return true
	})
}

// A restart must bring back the settings that the administrator chose, also when
// a node saved them to its files before.
func TestClusterRestartKeepsSettings(t *testing.T) {
	for name, saves := range map[string]bool{"replicated": false, "replicated and saved": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := startRESTCluster(t)
			for _, tt := range []struct{ method, path, body string }{
				{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "self") + `}`},
				{http.MethodPut, "/acl/default", `{"policy":"allow"}`},
				{http.MethodPatch, "/config/logging", `{"level":"warn"}`},
			} {
				status, body := c.send(c.leader(), tt.method, tt.path, tt.body)
				testutil.Equal(t, tt.path+": "+body, status/100, 2)
			}
			before := c.waitForSettings()
			if saves {
				for _, srv := range c.servers {
					status, body := c.send(srv, http.MethodPost, "/acl/save", "")
					testutil.Equal(t, "save: "+body, status, http.StatusOK)
				}
			}
			c.restart()
			waitFor(t, "the settings come back", func() bool {
				_, logs := c.send(c.leader(), http.MethodGet, "/config/logging", "")
				return strings.Contains(logs, `"level":"warn"`)
			})
			testutil.Equal(t, "settings after the restart", c.waitForSettings(), before)
		})
	}
}

// After the first change the cluster owns the rules. A file that somebody edited
// while the nodes were down must not move a replayed change to another rule.
func TestClusterRestartIgnoresEditedRuleFile(t *testing.T) {
	c := startRESTCluster(t)
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "self") + `}`},
		{http.MethodDelete, "/acl/rules/0", ""},
	} {
		status, body := c.send(c.leader(), tt.method, tt.path, tt.body)
		testutil.Equal(t, tt.path+": "+body, status/100, 2)
	}
	before := c.waitForSettings()

	stopCluster(t, c.servers)
	for _, srv := range c.servers {
		testutil.NoError(t, os.WriteFile(srv.config.ACLFile, []byte(editedClusterACL), 0o600))
	}
	c.servers = startCluster(t, c.dir, c.peers)
	waitFor(t, "the rules come back", func() bool { return c.settings(c.leader()) == before })
	testutil.Equal(t, "settings after the restart", c.waitForSettings(), before)
}

// An edit of the file on one running node must not give that node other rules
// than the rest of the cluster.
func TestClusterIgnoresRuleFileOfOneNode(t *testing.T) {
	c := startRESTCluster(t)
	status, body := c.send(c.leader(), http.MethodPost, "/acl/rules", `{"rule":`+fmt.Sprintf(clusterRule, "self")+`}`)
	testutil.Equal(t, "add a rule: "+body, status, http.StatusCreated)
	before := c.waitForSettings()

	for _, srv := range c.servers {
		testutil.NoError(t, os.WriteFile(srv.config.ACLFile, []byte(editedClusterACL), 0o600))
		status, body := c.send(srv, http.MethodPost, "/acl/reload", "")
		testutil.Equal(t, "reload: "+body, status, http.StatusConflict)
	}
	// The file watcher sees an edit within 300 ms.
	time.Sleep(time.Second)
	for _, srv := range c.servers {
		testutil.Equal(t, "settings after the edit", c.settings(srv), before)
	}
}

// The log of an older version holds single changes. The first leader of this
// version must store the complete rules, so that a later edit of the file does
// not change what the cluster uses.
func TestClusterCompletesRulesOfOlderLog(t *testing.T) {
	rule := &raft.ACLRuleData{Target: "*", Subject: "self", Scope: "subtree", Rights: []string{"read"}}
	c := startRESTCluster(t,
		testutil.Must(raft.CreateACLAddRuleCommand(rule, -1, 1))(t),
		testutil.Must(raft.CreateACLDeleteRuleCommand(0, 2))(t))
	waitFor(t, "every node has the complete rules", func() bool {
		for _, srv := range c.servers {
			if srv.aclManager.GetVersion() < 3 || srv.aclManager.HasSingleChanges() {
				return false
			}
		}
		return true
	})
	before := c.waitForSettings()
	if !strings.Contains(before, `"subject":"self"`) || !strings.Contains(before, `"count":1`) {
		t.Fatalf("settings = %s, want only the added rule", before)
	}

	stopCluster(t, c.servers)
	for _, srv := range c.servers {
		testutil.NoError(t, os.WriteFile(srv.config.ACLFile, []byte(editedClusterACL), 0o600))
	}
	c.servers = startCluster(t, c.dir, c.peers)
	waitFor(t, "the rules come back", func() bool { return c.settings(c.leader()) == before })
	testutil.Equal(t, "settings after the edit", c.waitForSettings(), before)
}

const editedClusterACL = `defaultPolicy: allow
rules:
  - target: "*"
    subject: "anonymous"
    rights: [read]
  - target: "*"
    subject: "authenticated"
    rights: [read]
  - target: "*"
    subject: "*"
    rights: [read]
`

// Two changes at the same time start from the same rules. Neither may undo the
// other.
func TestClusterKeepsConcurrentRules(t *testing.T) {
	c := startRESTCluster(t)
	c.waitForSettings()
	leader := c.leader()
	const count = 10
	statuses := make([]int, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			subject := fmt.Sprintf("uid=user%d,%s", i, clusterUsers)
			statuses[i], _ = c.send(leader, http.MethodPost, "/acl/rules", `{"rule":`+fmt.Sprintf(clusterRule, subject)+`}`)
		})
	}
	wg.Wait()
	settings := c.waitForSettings()
	for i, status := range statuses {
		testutil.Equal(t, fmt.Sprintf("status of rule %d", i), status, http.StatusCreated)
		testutil.Equal(t, fmt.Sprintf("rule %d is there", i), strings.Contains(settings, fmt.Sprintf("uid=user%d,", i)), true)
	}
}

// A refused change must reach no node, and the answer must say that the request
// is wrong and not that the server failed.
func TestClusterRefusesInvalidSettings(t *testing.T) {
	c := startRESTCluster(t)
	status, body := c.send(c.leader(), http.MethodPost, "/acl/rules", `{"rule":`+fmt.Sprintf(clusterRule, "self")+`}`)
	testutil.Equal(t, "add a rule: "+body, status, http.StatusCreated)
	before := c.waitForSettings()

	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPost, "/acl/rules", `{"rule":{"subject":"*","rights":["all"]}}`},
		{http.MethodPost, "/acl/rules", `{"rule":{"target":"*","subject":"*"}}`},
		{http.MethodPut, "/acl/rules/2", fmt.Sprintf(clusterRule, "*")},
		{http.MethodPut, "/acl/rules/-1", fmt.Sprintf(clusterRule, "*")},
		{http.MethodDelete, "/acl/rules/2", ""},
		{http.MethodDelete, "/acl/rules/-1", ""},
		{http.MethodPut, "/acl/default", `{"policy":"maybe"}`},
		{http.MethodPatch, "/config/logging", `{"level":"loud"}`},
	} {
		status, body := c.send(c.leader(), tt.method, tt.path, tt.body)
		if status != http.StatusBadRequest && status != http.StatusNotFound {
			t.Errorf("%s %s %s = %d %s, want a refusal", tt.method, tt.path, tt.body, status, body)
		}
	}
	testutil.Equal(t, "settings after the refusals", c.waitForSettings(), before)
	sameEntries(t, c.servers, clusterBaseDNs)
	addClusterUser(t, c.servers, "after-refusals")
	sameEntries(t, c.servers, []string{"uid=after-refusals," + clusterUsers})
}

// Only the leader changes the settings. The other nodes name it.
func TestFollowerRefusesSettings(t *testing.T) {
	c := startRESTCluster(t)
	before := c.waitForSettings()
	leader := c.leader()
	for _, srv := range c.servers {
		if srv == leader {
			continue
		}
		for _, tt := range []struct{ method, path, body string }{
			{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "*") + `}`},
			{http.MethodPut, "/acl/default", `{"policy":"allow"}`},
			{http.MethodPatch, "/config/logging", `{"level":"debug"}`},
		} {
			status, body := c.send(srv, tt.method, tt.path, tt.body)
			testutil.Equal(t, "status of "+tt.path, status, http.StatusServiceUnavailable)
			if !strings.Contains(body, leader.config.Cluster.RaftAddr) {
				t.Errorf("%s = %s, want the address of the leader", tt.path, body)
			}
		}
	}
	testutil.Equal(t, "settings after the refusals", c.waitForSettings(), before)
}

// A load balancer sends writes to the one node that answers 200.
func TestClusterHealthNamesOneLeader(t *testing.T) {
	c := startRESTCluster(t)
	// The first elections can overlap, so ask for the leader in each round.
	waitFor(t, "all nodes agree on the leader", func() bool {
		leader := c.leader()
		for _, srv := range c.servers {
			if !c.agrees(srv, leader) {
				return false
			}
		}
		return true
	})
}

// agrees tells if only the leader reports itself as ready, and if the node names
// the leader and its address.
func (c *restCluster) agrees(srv, leader *LDAPServer) bool {
	c.t.Helper()
	want := http.StatusServiceUnavailable
	if srv == leader {
		want = http.StatusOK
	}
	for _, path := range []string{"/cluster/health", "/cluster/ready"} {
		if status, _ := c.send(srv, http.MethodGet, path, ""); status != want {
			return false
		}
	}
	id := fmt.Sprintf(`"leaderId":%d`, leader.config.Cluster.NodeID)
	for _, path := range []string{"/cluster/leader", "/cluster/status"} {
		_, body := c.send(srv, http.MethodGet, path, "")
		if !strings.Contains(body, id) || !strings.Contains(body, leader.config.Cluster.RaftAddr) {
			return false
		}
	}
	return true
}
