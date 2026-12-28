package replica

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// IdentityFileName is the name of the file that tells whose data a directory
// holds.
const IdentityFileName = "identity.json"

// recordName is the value with the clusterRecord.
const recordName = "cluster"

var (
	// ErrOtherData means that two servers hold data of different clusters.
	ErrOtherData = errors.New("replica: the other server has data of another cluster")

	// ErrLostData means that a server had data and has none now.
	ErrLostData = errors.New("replica: the data of this server is missing: remove the server from the cluster, " +
		"empty its data directory and add it again")
)

// clusterRecord is what the cluster knows about its servers besides the members.
type clusterRecord struct {
	// ID names the data. A restored database gets a new one, so the servers with
	// the old data cannot mix with it.
	ID string `json:"id"`

	// Joined are the members that have data. When one of them comes without data,
	// it lost what it confirmed. Its vote would then be worth nothing.
	Joined []uint64 `json:"joined"`

	// Removed are the servers that were members.
	Removed []uint64 `json:"removed,omitempty"`
}

func (m *Machine) clusterRecord() (clusterRecord, error) {
	var record clusterRecord
	data, exists, err := m.Value(recordName)
	if err != nil || !exists {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("stored cluster record: %w", err)
	}
	return record, nil
}

// identity tells the other servers whose data this one has. It implements
// peer.Membership. The file is written before the server confirms anything to a
// cluster, because the database can lose its last changes in a crash.
type identity struct {
	path    string
	machine *Machine

	mu     sync.Mutex
	stored identityFile
}

type identityFile struct {
	Data string `json:"data"`
	Node uint64 `json:"node"`
}

// openIdentity reads the identity of the data directory for the server node.
func openIdentity(machine *Machine, dir string, node uint64) (*identity, error) {
	i := &identity{path: filepath.Join(dir, IdentityFileName), machine: machine, stored: identityFile{Node: node}}
	data, err := os.ReadFile(i.path)
	if errors.Is(err, os.ErrNotExist) {
		return i, i.follow()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &i.stored); err != nil {
		return nil, fmt.Errorf("read %s: %w", i.path, err)
	}
	if i.stored.Node != node {
		return nil, fmt.Errorf("replica: the data directory belongs to server %d and not to server %d", i.stored.Node, node)
	}
	if _, err := os.Stat(filepath.Join(dir, LogFileName)); errors.Is(err, os.ErrNotExist) {
		return nil, ErrLostData
	} else if err != nil {
		return nil, err
	}
	return i, nil
}

// follow takes over the ID that the log brought.
func (i *identity) follow() error {
	if i.DataID() != "" {
		return nil
	}
	record, err := i.machine.clusterRecord()
	if err != nil || record.ID == "" {
		return err
	}
	return i.Adopt(record.ID)
}

// DataID implements peer.Membership.
func (i *identity) DataID() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.stored.Data
}

// Adopt implements peer.Membership.
func (i *identity) Adopt(dataID string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.stored.Data == dataID {
		return nil
	}
	if i.stored.Data != "" {
		return ErrOtherData
	}
	stored := identityFile{Data: dataID, Node: i.stored.Node}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFile(i.path, data); err != nil {
		return err
	}
	i.stored = stored
	return nil
}

// Removed implements peer.Membership.
func (i *identity) Removed(id uint64) (bool, error) {
	record, err := i.machine.clusterRecord()
	return slices.Contains(record.Removed, id), err
}

// HadData implements peer.Membership.
func (i *identity) HadData(id uint64) (bool, error) {
	record, err := i.machine.clusterRecord()
	return slices.Contains(record.Joined, id), err
}
