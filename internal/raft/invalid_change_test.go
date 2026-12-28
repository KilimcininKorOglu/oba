package raft

import (
	"errors"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// refusingACLApplier refuses each default policy, as the ACL manager does for a
// policy other than allow and deny.
type refusingACLApplier struct{ ACLApplier }

func (refusingACLApplier) SetDefaultPolicyFromRaft(string) error {
	return errors.New("invalid policy")
}

// TestInvalidChangeKeepsNodeRunning proves that a committed config or ACL change
// with invalid content does not stop the node. Every node replays the log at
// start, so a stop would keep the whole cluster down.
func TestInvalidChangeKeepsNodeRunning(t *testing.T) {
	configCommand := func(section string, data map[string]string) *Command {
		return testutil.Must(CreateConfigUpdateCommand(section, data, 1))(t)
	}
	commands := map[string]*Command{
		"unknown section":    configCommand("no-such-section", map[string]string{"level": "debug"}),
		"invalid number":     configCommand("server", map[string]string{"maxConnections": "many"}),
		"invalid ACL policy": testutil.Must(CreateACLSetDefaultCommand("maybe", 1))(t),
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			manager := config.NewConfigManager(config.DefaultConfig(), "")
			before := *manager.GetConfig()
			node := startConfigNode(t, manager)

			if err := node.Propose(command); err == nil {
				t.Error("Propose() of an invalid change = nil, want an error")
			}
			testutil.Equal(t, "max connections", manager.GetConfig().Server.MaxConnections, before.Server.MaxConnections)

			valid := configCommand("logging", map[string]string{"level": "debug"})
			testutil.NoError(t, node.Propose(valid))
			testutil.Equal(t, "log level", manager.GetConfig().Logging.Level, "debug")
		})
	}
}

// startConfigNode starts a node that leads a cluster of one.
func startConfigNode(t *testing.T, manager *config.ConfigManager) *Node {
	t.Helper()
	sm := NewObaDBStateMachine(NewMockStorageEngine())
	sm.SetConfigApplier(manager)
	sm.SetACLApplier(refusingACLApplier{})

	const addr = "localhost:4445"
	node := testutil.Must(NewNode(&NodeConfig{
		ID:               1,
		Addr:             addr,
		Peers:            []*Peer{{ID: 1, Addr: addr}},
		ElectionTimeout:  50 * time.Millisecond,
		HeartbeatTimeout: 20 * time.Millisecond,
	}, sm, NewInMemoryNetwork().NewTransport(1, addr)))(t)
	testutil.NoError(t, node.Start())
	t.Cleanup(node.Stop)

	for deadline := time.Now().Add(10 * time.Second); !node.IsLeader(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the node did not become leader")
		}
	}
	return node
}
