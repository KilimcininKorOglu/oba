package replica

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/peer"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// keepInterval is the time between two looks at the cluster record.
	keepInterval = time.Second

	membersKind = "members"
	helloKind   = "hello"
)

// ErrMemberRefused means that a change of the members is not possible.
var ErrMemberRefused = errors.New("replica: the members cannot change like this")

// ClusterConfig describes a server that can have other members.
type ClusterConfig struct {
	Listen      string // The address of the cluster port
	Address     string // The address under which the other servers reach it
	Credentials *peer.Credentials

	// Members are the first members of a new cluster, this one included. They
	// count only at the very first start.
	Members consensus.Members

	// Join means that a server without data waits until a cluster adds it.
	Join bool

	Heartbeat        time.Duration
	SnapshotInterval uint64
}

// network is what a store needs of the other servers.
type network interface {
	Request(ctx context.Context, to consensus.Member, request []byte) (answer []byte, sent bool, err error)
	Close() error
}

// OpenCluster opens the database of a server that can have other members. The
// server answers the others before it returns.
func OpenCluster(db *engine.ObaDB, listener Listener, dir string, logger consensus.Logger, config ClusterConfig) (*Store, error) {
	id := config.Credentials.Node
	bootstrap := config.Members
	if config.Join {
		bootstrap = nil
	}
	// The other servers hold data from before a restore.
	if err := startOver(db, dir, consensus.Member{ID: id, Addr: config.Address}); err != nil {
		return nil, err
	}
	var transport *peer.Transport
	store, err := start(db, listener, consensus.Config{
		ID:               id,
		LogPath:          filepath.Join(dir, LogFileName),
		Logger:           logger,
		Bootstrap:        bootstrap,
		Heartbeat:        config.Heartbeat,
		SnapshotInterval: config.SnapshotInterval,
	}, func(s *Store) (consensus.Transport, error) {
		var err error
		transport, err = peer.Listen(peer.Config{
			Address: config.Listen, Credentials: config.Credentials, Membership: s.identity, Logger: logger,
		})
		if err != nil {
			return nil, err
		}
		s.network, s.address = transport, config.Address
		return transport, nil
	})
	if err != nil {
		return nil, err
	}
	if err := finishRestore(dir); err != nil {
		return nil, errors.Join(err, store.Close())
	}
	if err := store.nameData(); err != nil {
		return nil, errors.Join(err, store.Close())
	}
	transport.Serve(store.node, store.answer)
	store.startKeeper()
	return store, nil
}

// nameData gives the data of a server without other members its ID, before
// another server can bring one.
func (s *Store) nameData() error {
	if s.SoleServer() == 0 || s.identity.DataID() != "" {
		return nil
	}
	id, err := newRequestID()
	if err != nil {
		return err
	}
	return s.identity.Adopt(fmt.Sprintf("%x", id))
}

// startKeeper keeps the record of the cluster right.
func (s *Store) startKeeper() {
	s.keeper.Go(func() {
		ticker := time.NewTicker(keepInterval)
		defer ticker.Stop()
		for {
			if err := s.keep(); err != nil && s.ctx.Err() == nil {
				s.logger.Warn("cluster record not up to date", "error", err)
			}
			select {
			case <-ticker.C:
			case <-s.ctx.Done():
				return
			}
		}
	})
}

// keep follows the record and the address of this server. The leader also
// updates the record.
func (s *Store) keep() error {
	if err := s.identity.follow(); err != nil {
		return err
	}
	status := s.Status()
	if own, exists := status.Members.Find(status.ID); exists && status.Leader != 0 && s.address != "" && own.Addr != s.address {
		if err := s.AddMember(s.ctx, status.ID, s.address); err != nil {
			return fmt.Errorf("change the address of this server: %w", err)
		}
	}
	if !status.Ready {
		return nil
	}
	if err := s.updateRecord(s.ctx, s.greetMembers()); err != nil {
		return err
	}
	// The record can have brought the ID. This server counts as joined only with
	// the ID on its disk: without it, the others would refuse it after a restart.
	if err := s.identity.follow(); err != nil {
		return err
	}
	return s.updateRecord(s.ctx, nil)
}

// greetMembers gives the ID of the data to the members that do not have it on
// their disks yet, and returns those that have it now.
func (s *Store) greetMembers() []uint64 {
	record, err := s.clusterRecord()
	if err != nil || record.ID == "" || s.network == nil {
		return nil
	}
	var greeted []uint64
	status := s.Status()
	for _, member := range status.Members {
		if member.ID != status.ID && !slices.Contains(record.Joined, member.ID) && s.greet(member, record.ID) {
			greeted = append(greeted, member.ID)
		}
	}
	return greeted
}

func (s *Store) greet(member consensus.Member, dataID string) bool {
	ctx, cancel := context.WithTimeout(s.ctx, keepInterval)
	defer cancel()
	answer, _, err := s.network.Request(ctx, member, encodeRequest(request{kind: helloKind, change: []byte(dataID)}))
	if err != nil {
		return false // The next look tries again.
	}
	_, err = decodeAnswer(answer, nil)
	return err == nil
}

// updateRecord makes the record fit the members. The greeted ones have the data.
func (s *Store) updateRecord(ctx context.Context, greeted []uint64) error {
	same := errors.New("the record is right")
	err := s.Write(ctx, recordName, func() (Operation, error) {
		before, err := s.clusterRecord()
		if err != nil {
			return nil, err
		}
		status := s.node.Status()
		known, joined := before, slices.Clone(greeted)
		if own := s.identity.DataID(); own != "" {
			known.ID = cmp.Or(before.ID, own)
			joined = append(joined, status.ID)
		}
		after, err := known.updated(status.Members, joined)
		if err != nil {
			return nil, err
		}
		if reflect.DeepEqual(before, after) {
			return nil, same
		}
		data, err := json.Marshal(after)
		return Set{Name: recordName, Value: data}, err
	})
	if errors.Is(err, same) {
		return nil
	}
	return err
}

// updated returns the record for the present members.
func (r clusterRecord) updated(members consensus.Members, greeted []uint64) (clusterRecord, error) {
	after := clusterRecord{ID: r.ID}
	if after.ID == "" {
		id, err := newRequestID()
		if err != nil {
			return r, err
		}
		after.ID = fmt.Sprintf("%x", id)
	}
	for _, member := range members {
		if slices.Contains(greeted, member.ID) || slices.Contains(r.Joined, member.ID) {
			after.Joined = append(after.Joined, member.ID)
		}
	}
	for _, id := range slices.Concat(r.Joined, r.Removed) {
		if _, exists := members.Find(id); !exists {
			after.Removed = append(after.Removed, id)
		}
	}
	slices.Sort(after.Removed)
	after.Removed = slices.Compact(after.Removed)
	return after, nil
}

// memberChange is a change of the members on its way to the leader.
type memberChange struct {
	ID     uint64 `json:"id"`
	Addr   string `json:"addr,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}

// AddMember adds a server to the cluster, or changes the address of a member. A
// new server gets the data first and its vote as soon as it has caught up.
func (s *Store) AddMember(ctx context.Context, id uint64, addr string) error {
	return s.submitMember(ctx, memberChange{ID: id, Addr: addr})
}

// RemoveMember removes a server from the cluster. A server that is no member
// needs no change.
func (s *Store) RemoveMember(ctx context.Context, id uint64) error {
	return s.submitMember(ctx, memberChange{ID: id, Remove: true})
}

func (s *Store) submitMember(ctx context.Context, change memberChange) error {
	if s.network == nil {
		return fmt.Errorf("%w: this server has no cluster port, see cluster.enabled", ErrMemberRefused)
	}
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	_, err = s.Submit(ctx, membersKind, data)
	return err
}

// changeMembers is the service for memberChange.
func (s *Store) changeMembers(ctx context.Context, _ Writer, data []byte) error {
	var change memberChange
	if err := json.Unmarshal(data, &change); err != nil {
		return err
	}
	if err := s.changeMember(ctx, change); err != nil {
		return memberError(err)
	}
	if err := s.updateRecord(ctx, nil); err != nil {
		// The members changed all the same, and the keeper tries again.
		s.logger.Warn("cluster record not up to date", "error", err)
	}
	return nil
}

func (s *Store) changeMember(ctx context.Context, change memberChange) error {
	member, exists := s.node.Status().Members.Find(change.ID)
	switch {
	case change.Remove && !exists, !change.Remove && exists && member.Addr == change.Addr:
		return nil // An earlier attempt made the change.
	case change.Remove:
		return s.node.RemoveMember(ctx, change.ID)
	case exists:
		return s.node.SetAddress(ctx, change.ID, change.Addr)
	}
	return s.node.AddMember(ctx, change.ID, change.Addr)
}

// memberError tells if another attempt can help.
func memberError(err error) error {
	switch {
	case errors.Is(err, consensus.ErrUnknown):
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	case errors.Is(err, consensus.ErrInvalidChange):
		return fmt.Errorf("%w: %w", ErrMemberRefused, err)
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
