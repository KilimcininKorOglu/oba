package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// serverCluster runs several servers with certificates of the cluster command.
type serverCluster struct {
	t       *testing.T
	certs   string
	peers   []config.PeerConfig
	configs map[uint64]*config.Config
	servers map[uint64]*liveServer // The running ones
}

func newServerCluster(t *testing.T, peers int) *serverCluster {
	t.Helper()
	c := &serverCluster{t: t, certs: t.TempDir(), configs: map[uint64]*config.Config{}, servers: map[uint64]*liveServer{}}
	testutil.Equal(t, "init-ca", clusterCmd([]string{"init-ca", "-out", c.certs}), 0)
	for id := range peers {
		c.peers = append(c.peers, config.PeerConfig{ID: uint64(id) + 1, Addr: freeAddr(t)})
	}
	for _, p := range c.peers {
		cluster := &c.configure(p.ID, p.Addr).Cluster
		cluster.Peers, cluster.Address, cluster.Join = c.peers, "", false
	}
	t.Cleanup(func() {
		for _, s := range c.servers {
			s.stop()
		}
	})
	return c
}

// configure prepares a server that waits for a cluster to join.
func (c *serverCluster) configure(id uint64, addr string) *config.Config {
	c.t.Helper()
	testutil.Equal(c.t, "issue-cert", clusterCmd([]string{"issue-cert", "-ca", c.certs, "-out", c.certs, "-node", fmt.Sprint(id)}), 0)
	cfg := directoryConfig()
	cfg.Server.Address, cfg.Server.TLSAddress, cfg.Storage.DataDir = "", "", c.t.TempDir()
	cfg.ACL.Rules = exampleRules()
	cfg.REST.Enabled, cfg.REST.Address, cfg.REST.RateLimit = true, freeAddr(c.t), 1000
	cfg.Cluster = config.ClusterConfig{
		Enabled: true, Listen: addr, Address: addr, Join: true, SnapshotInterval: 10000,
		CACert: filepath.Join(c.certs, "ca.crt"),
		Cert:   filepath.Join(c.certs, fmt.Sprintf("node-%d.crt", id)),
		Key:    filepath.Join(c.certs, fmt.Sprintf("node-%d.key", id)),
	}
	c.configs[id] = cfg
	return cfg
}

func (c *serverCluster) start(ids ...uint64) {
	c.t.Helper()
	for _, id := range ids {
		cfg := *c.configs[id]
		testutil.Equal(c.t, "configuration errors", len(config.ValidateConfig(&cfg)), 0)
		srv := testutil.Must(NewServer(&cfg))(c.t)
		s := &liveServer{LDAPServer: srv, t: c.t, stopped: make(chan error, 1), client: &http.Client{Timeout: 20 * time.Second}}
		go func() { s.stopped <- srv.Start() }()
		c.servers[id] = s
	}
	for _, id := range ids {
		waitFor(c.t, "the REST API answers", func() bool {
			resp, err := c.servers[id].client.Get(c.servers[id].url("/health"))
			return err == nil && resp.Body.Close() == nil
		})
	}
}

func (c *serverCluster) stop(id uint64) {
	c.t.Helper()
	c.servers[id].stop()
	delete(c.servers, id)
}

func (c *serverCluster) leader() (leader uint64) {
	c.t.Helper()
	waitFor(c.t, "a leader with the base entries", func() bool {
		for id, s := range c.servers {
			if s.store.Status().Ready && s.hasBaseEntries() {
				leader = id
			}
		}
		return leader != 0
	})
	return leader
}

func (c *serverCluster) root(id uint64) *ldapClient {
	c.t.Helper()
	return connectAs(c.t, c.servers[id].LDAPServer, rootDN, rootPW)
}

// checkEqual waits until all servers hold the same entries, settings and rules.
func (c *serverCluster) checkEqual() {
	c.t.Helper()
	content := func(s *liveServer) []any {
		return []any{entriesOf(c.t, s.LDAPServer), s.configManager.GetConfig().REST.RateLimit, len(s.aclManager.GetRules())}
	}
	want := content(c.servers[c.leader()])
	for id, s := range c.servers {
		waitFor(c.t, fmt.Sprintf("server %d has the content of the leader", id), func() bool {
			return s.hasBaseEntries() && reflect.DeepEqual(content(s), want)
		})
	}
}

func (l *liveServer) hasBaseEntries() bool {
	entry, err := l.backend.GetEntry(usersDN)
	return err == nil && entry != nil
}

func (l *liveServer) status(method, path, body string) int {
	l.t.Helper()
	resp, _ := l.send(method, path, body)
	return resp.StatusCode
}

// checkWrites sends each kind of write to a server. The codes are those of RFC
// 4511 and must not depend on the server.
func (c *serverCluster) checkWrites(id uint64) {
	c.t.Helper()
	s, root := c.servers[id], c.root(id)
	uid := fmt.Sprintf("user%d", id)
	dn, moved := "uid="+uid+","+usersDN, "uid=moved"+uid+","+usersDN
	const missing = "uid=missing," + usersDN
	move := &ldap.ModifyDNRequest{Entry: dn, NewRDN: "uid=moved" + uid, DeleteOldRDN: true}
	equal := func(what string, got, want ldap.ResultCode) {
		c.t.Helper()
		testutil.Equal(c.t, fmt.Sprintf("server %d: %s", id, what), got, want)
	}
	equal("add", root.add(dn, userAttributes(uid)), ldap.ResultSuccess)
	equal("add again", root.add(dn, userAttributes(uid)), ldap.ResultEntryAlreadyExists)
	equal("add below nothing", root.add("cn=x,"+missing, userAttributes("x")), ldap.ResultNoSuchObject)
	user := connectAs(c.t, s.LDAPServer, dn, userSecret) // The server shows its own write at once.
	equal("change of the own entry", user.replace(dn, "mail", "new@example.com"), ldap.ResultSuccess)
	equal("change of another entry", user.replace(usersDN, "description", "x"), ldap.ResultInsufficientAccessRights)
	equal("change of a missing entry", root.replace(missing, "mail", "x@example.com"), ldap.ResultNoSuchObject)
	equal("new password", root.replace(dn, "userPassword", "New-secret-1"), ldap.ResultSuccess)
	equal("login with it", connect(c.t, s.LDAPServer).bind(dn, "New-secret-1"), ldap.ResultSuccess)
	equal("move without the right", user.request(ldap.ApplicationModifyDNRequest, move), ldap.ResultInsufficientAccessRights)
	equal("move", root.request(ldap.ApplicationModifyDNRequest, move), ldap.ResultSuccess)
	user = connectAs(c.t, s.LDAPServer, moved, "New-secret-1") // The move ended the login of the old name.
	equal("delete without the right", user.delete(moved), ldap.ResultInsufficientAccessRights)
	equal("delete of a parent", root.delete(usersDN), ldap.ResultNotAllowedOnNonLeaf)
	equal("delete of a missing entry", root.delete(dn), ldap.ResultNoSuchObject)
	c.checkAdministration(id, moved)
	equal("add for the delete", root.add(dn, userAttributes(uid)), ldap.ResultSuccess)
	equal("delete", root.delete(dn), ldap.ResultSuccess)
}

func (c *serverCluster) checkAdministration(id uint64, dn string) {
	c.t.Helper()
	s, entry := c.servers[id], "/entries/"+url.PathEscape(dn)
	const rule = `{"index":-1,"rule":{"target":"*","subject":"cn=reader,dc=example,dc=com","rights":["read"]}}`
	rules := len(s.aclManager.GetRules())
	for _, tt := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, entry + "/disable", "", http.StatusOK},
		{http.MethodPost, entry + "/enable", "", http.StatusOK},
		{http.MethodPost, entry + "/unlock", "", http.StatusOK},
		{http.MethodPatch, "/config/rest", fmt.Sprintf(`{"rateLimit":%d}`, 2000+id), http.StatusOK},
		{http.MethodPatch, "/config/rest", `{"rateLimit":-1}`, http.StatusBadRequest},
		{http.MethodPost, "/acl/rules", rule, http.StatusCreated},
		{http.MethodPost, "/acl/rules", strings.Replace(rule, "read\"]", "fly\"]", 1), http.StatusBadRequest},
	} {
		testutil.Equal(c.t, fmt.Sprintf("server %d: %s %s %s", id, tt.method, tt.path, tt.body), s.status(tt.method, tt.path, tt.body), tt.want)
	}
	testutil.Equal(c.t, "rate limit after the change", uint64(s.configManager.GetConfig().REST.RateLimit), 2000+id)
	testutil.Equal(c.t, "rules after the change", len(s.aclManager.GetRules()), rules+1)
}

// checkLinks deletes the only member of a group. The leader refuses it, and each
// server must tell its client the name of the group.
func (c *serverCluster) checkLinks(id uint64) {
	c.t.Helper()
	s, root := c.servers[id], c.root(id)
	uid := fmt.Sprintf("member%d", id)
	dn, group := "uid="+uid+","+usersDN, fmt.Sprintf("cn=group%d,ou=groups,dc=example,dc=com", id)
	testutil.Equal(c.t, "add the member", root.add(dn, userAttributes(uid)), ldap.ResultSuccess)
	testutil.Equal(c.t, "add the group", root.add(group, map[string]string{"objectClass": "groupOfNames", "member": dn}), ldap.ResultSuccess)
	testutil.Equal(c.t, "delete over LDAP", root.delete(dn), ldap.ResultUnwillingToPerform)
	resp, body := s.send(http.MethodDelete, "/entries/"+url.PathEscape(dn), "")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, `"link_required"`) || !strings.Contains(body, group) {
		c.t.Errorf("server %d: delete over REST = %d %s, want a conflict with %s", id, resp.StatusCode, body, group)
	}
	connectAs(c.t, s.LDAPServer, dn, userSecret) // The member is still there.
}

// docs/cluster-design.md, promise 3.
func TestEachWriteWorksOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	c.leader()
	for id := range c.servers {
		waitFor(t, "the base entries", c.servers[id].hasBaseEntries)
		c.checkWrites(id)
		c.checkLinks(id)
		c.checkEqual()
	}
}

// docs/cluster-design.md, promises 1 and 2. A majority must run for a write. The
// last server still answers logins, but it must not confirm anything.
func TestClusterWorksWithoutOneServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.start(1, 2, 3)
	first := c.leader()
	testutil.Equal(t, "add alice", c.root(first).add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	c.checkEqual()

	c.stop(first)
	for id := range c.servers {
		connectAs(t, c.servers[id].LDAPServer, aliceDN, userSecret)
		dn := fmt.Sprintf("uid=after%d,%s", id, usersDN)
		testutil.Equal(t, "add without the first leader", c.root(id).add(dn, userAttributes(fmt.Sprint("after", id))), ldap.ResultSuccess)
	}
	c.start(first)
	c.checkEqual()

	second := c.leader()
	c.stop(second)
	c.leader()
	for id := range c.servers {
		if len(c.servers) > 1 {
			c.stop(id)
		}
	}
	for _, last := range c.servers {
		connectAs(t, last.LDAPServer, aliceDN, userSecret)
		root := connectAs(t, last.LDAPServer, rootDN, rootPW)
		waitFor(t, "the last server is not ready", func() bool {
			return last.status(http.MethodGet, "/cluster/ready", "") == http.StatusServiceUnavailable
		})
		before := entriesOf(t, last.LDAPServer)
		testutil.Equal(t, "status of a new setting", last.status(http.MethodPatch, "/config/rest", `{"rateLimit":7}`), http.StatusServiceUnavailable)
		testutil.Equal(t, "rate limit", last.configManager.GetConfig().REST.RateLimit, 1000)
		root.send(ldap.ApplicationDelRequest, testutil.Must((&ldap.DeleteRequest{DN: aliceDN}).Encode())(t))
		testutil.NoError(t, root.conn.SetDeadline(time.Now().Add(20*time.Second))) // The server looks for a leader for ten seconds.
		testutil.Equal(t, "delete without a majority", resultCode(t, root.receive()), ldap.ResultUnavailable)
		if after := entriesOf(t, last.LDAPServer); !reflect.DeepEqual(after, before) {
			t.Errorf("a refused write changed the entries to %v, want %v", after, before)
		}
	}
}

// docs/cluster-design.md, promise 6. A single server grows to a cluster, and the
// server that founded it leaves, all without a stop.
func TestServersJoinAndLeave(t *testing.T) {
	c := newServerCluster(t, 1)
	c.start(1)
	c.leader()
	testutil.Equal(t, "add alice", c.root(1).add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	for id := uint64(2); id <= 3; id++ {
		addr := freeAddr(t)
		c.configure(id, addr)
		c.start(id)
		testutil.Equal(t, "a new server is ready", c.servers[id].status(http.MethodGet, "/cluster/ready", ""), http.StatusServiceUnavailable)
		// The request goes to the server that joined last, which need not lead.
		waitFor(t, "a member to ask", func() bool { return c.servers[id-1].status(http.MethodGet, "/cluster/ready", "") == http.StatusOK })
		testutil.Equal(t, "add a member", c.servers[id-1].status(http.MethodPut, fmt.Sprintf("/cluster/members/%d", id), `{"address":"`+addr+`"}`), http.StatusOK)
		waitFor(t, "the new server is ready", func() bool {
			return c.servers[id].status(http.MethodGet, "/cluster/ready", "") == http.StatusOK
		})
		connectAs(t, c.servers[id].LDAPServer, aliceDN, userSecret) // A ready server has the data.
		c.checkEqual()
	}

	testutil.Equal(t, "remove the founder", c.servers[3].status(http.MethodDelete, "/cluster/members/1", ""), http.StatusOK)
	c.stop(1)
	c.checkWrites(2)
	c.checkWrites(3)
	c.checkEqual()
	connectAs(t, c.servers[3].LDAPServer, aliceDN, userSecret)
}

// checkMarkers asks a server for the test lines. Want holds their number by
// server and the servers that did not answer.
func (l *liveServer) checkMarkers(name, want string) {
	l.t.Helper()
	resp, body := l.send(http.MethodGet, "/logs?limit=1000&search=marker&source=test", "")
	testutil.Equal(l.t, "status of the logs: "+body, resp.StatusCode, http.StatusOK)
	var page struct {
		Entries []struct {
			Node uint64 `json:"node"`
		} `json:"entries"`
		Missing []uint64 `json:"missing_nodes"`
	}
	testutil.NoError(l.t, json.Unmarshal([]byte(body), &page))
	nodes := map[uint64]int{}
	for _, entry := range page.Entries {
		nodes[entry.Node]++
	}
	testutil.Equal(l.t, name, fmt.Sprint(nodes, page.Missing), want)
}

// docs/cluster-design.md, promise 7 and Server Logs: each server keeps its own
// logs, no line enters the replicated log, and every server shows all of them.
func TestLogsOfAllServersAreVisibleOnEach(t *testing.T) {
	c := newServerCluster(t, 3)
	for _, cfg := range c.configs {
		cfg.Logging.Store = config.LogStoreConfig{Enabled: true, DBPath: t.TempDir(), MaxEntries: 1000}
	}
	c.start(1, 2, 3)
	c.checkEqual()
	for id, s := range c.servers {
		for range id {
			testutil.NoError(t, s.logger.GetStore().Write("warn", "marker", "test", "", "", nil))
		}
	}
	const all = "map[1:1 2:2 3:3] []"
	for id, s := range c.servers {
		s.checkMarkers(fmt.Sprintf("lines on server %d", id), all)
	}
	testutil.Equal(t, "add alice", c.root(1).add(aliceDN, userAttributes("alice")), ldap.ResultSuccess)
	replicated := testutil.Must(os.ReadFile(filepath.Join(c.configs[1].Storage.DataDir, replica.LogFileName)))(t)
	testutil.Equal(t, "the replicated log holds the entry", bytes.Contains(replicated, []byte("alice@example.com")), true)
	testutil.Equal(t, "the replicated log holds a log line", bytes.Contains(replicated, []byte("marker")), false)

	c.stop(3)
	c.servers[1].checkMarkers("lines without server 3", "map[1:1 2:2] [3]")
	c.start(3)
	c.servers[1].checkMarkers("lines after the restart", all)
	testutil.Equal(t, "clear", c.servers[2].status(http.MethodDelete, "/logs", ""), http.StatusOK)
	c.servers[1].checkMarkers("lines after the clear", "map[] []")
}

// acceptsToken tells if an endpoint for the administrator accepts the token. A
// server that has not received the key of the cluster yet answers 503.
func (l *liveServer) acceptsToken(token string) bool {
	l.t.Helper()
	resp, body := l.send(http.MethodGet, "/logs/stats", "", "Authorization", "Bearer "+token)
	if !slices.Contains([]int{http.StatusOK, http.StatusUnauthorized, http.StatusServiceUnavailable}, resp.StatusCode) {
		l.t.Fatalf("answer to a token = %d %s", resp.StatusCode, body)
	}
	return resp.StatusCode == http.StatusOK
}

// forgedToken makes an administrator token the way RFC 7519 and RFC 7515 define it.
func forgedToken(key string) string {
	encode := base64.RawURLEncoding.EncodeToString
	message := encode([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." +
		encode(fmt.Appendf(nil, `{"dn":%q,"iat":1,"exp":%d}`, rootDN, time.Now().Add(time.Hour).Unix()))
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return message + "." + encode(mac.Sum(nil))
}

// A load balancer sends each request to another server, so a login must be valid
// on all of them, also after a restart. Without rest.jwtSecret nobody may know the
// key.
func TestLoginIsValidOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	for _, cfg := range c.configs {
		cfg.Logging.Store = config.LogStoreConfig{Enabled: true, DBPath: t.TempDir(), MaxEntries: 1000}
	}
	c.start(1, 2, 3)
	c.checkEqual()
	var login struct {
		Token string `json:"token"`
	}
	waitFor(t, "a login with a token", func() bool {
		resp, body := c.servers[1].send(http.MethodPost, "/auth/bind", fmt.Sprintf(`{"dn":%q,"password":%q}`, rootDN, rootPW))
		return resp.StatusCode == http.StatusOK && json.Unmarshal([]byte(body), &login) == nil
	})
	check := func(when string) {
		for id, s := range c.servers {
			waitFor(t, fmt.Sprintf("the token is valid on server %d %s", id, when), func() bool { return s.acceptsToken(login.Token) })
			testutil.Equal(t, "forged token accepted "+when, s.acceptsToken(forgedToken("")), false)
		}
	}
	check("after the login")
	for _, id := range []uint64{1, 2, 3} {
		c.stop(id)
	}
	c.start(1, 2, 3)
	check("after the restart")
}

func TestServerWithTheWrongCertificateDoesNotStart(t *testing.T) {
	c := newServerCluster(t, 2)
	for name, change := range map[string]func(*config.ClusterConfig){
		"no file":                  func(cluster *config.ClusterConfig) { cluster.Cert += ".missing" },
		"key of another server":    func(cluster *config.ClusterConfig) { cluster.Key = c.configs[2].Cluster.Key },
		"certificate of no member": func(cluster *config.ClusterConfig) { cluster.Peers = c.peers[1:] },
	} {
		cfg := *c.configs[1]
		cfg.Storage.DataDir = t.TempDir()
		change(&cfg.Cluster)
		if srv, err := NewServer(&cfg); err == nil {
			t.Errorf("%s: the server starts", name)
			testutil.NoError(t, srv.discard())
		}
	}
}

// A server whose log stopped would answer with old data for ever.
func TestServerEndsWithItsLog(t *testing.T) {
	srv := testutil.Must(newOfflineServer(directoryConfig(), t.TempDir()))(t)
	ended := make(chan error, 1)
	blocked := make(chan struct{})
	srv.wg.Go(func() { <-blocked }) // A client that is still connected
	go func() { ended <- srv.run() }()
	waitFor(t, "the server runs", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.running
	})
	testutil.NoError(t, srv.store.Close())
	waitFor(t, "the server stops", func() bool { return srv.ctx.Err() != nil })
	close(blocked)
	if err := <-ended; !errors.Is(err, errStoreStopped) {
		t.Errorf("run() = %v, want %v", err, errStoreStopped)
	}
}

func TestClusterCommandKeepsTheAuthority(t *testing.T) {
	dir := t.TempDir()
	run := func(want int, args ...string) {
		t.Helper()
		testutil.Equal(t, strings.Join(args, " "), clusterCmd(args), want)
	}
	read := func(name string) string { return string(testutil.Must(os.ReadFile(filepath.Join(dir, name)))(t)) }
	run(1, "issue-cert", "-ca", dir, "-out", dir, "-node", "1")
	run(0, "init-ca", "-out", dir)
	before := read("ca.crt") + read("ca.key")
	run(1, "init-ca", "-out", dir)
	testutil.Equal(t, "authority", read("ca.crt")+read("ca.key"), before)

	for _, args := range [][]string{{}, {"-node", "0"}, {"-node", "-1"}, {"-node", "1", "-days", "0"}, {"-node", "1", "2"}} {
		run(1, append([]string{"issue-cert", "-ca", dir, "-out", dir}, args...)...)
	}
	testutil.Equal(t, "files", len(testutil.Must(os.ReadDir(dir))(t)), 2)

	run(0, "issue-cert", "-ca", dir, "-out", dir, "-node", "1")
	first := read("node-1.crt")
	run(0, "issue-cert", "-ca", dir, "-out", dir, "-node", "1")
	testutil.Equal(t, "the certificate is renewed", read("node-1.crt") != first, true)
	for _, name := range []string{"ca.key", "node-1.key"} {
		mode := testutil.Must(os.Stat(filepath.Join(dir, name)))(t).Mode().Perm()
		testutil.Equal(t, "mode of "+name, mode, os.FileMode(0o600))
	}
	run(1, "fly")
	run(0, "help")
}
