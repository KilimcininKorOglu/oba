package replica

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// LogFileName is the name of the replicated log in the data directory.
	LogFileName = "consensus.log"

	// DefaultHeartbeat is the time between two signs of the leader.
	DefaultHeartbeat = 100 * time.Millisecond

	// DefaultSnapshotInterval is the number of log entries that stay for members
	// that are a little behind.
	DefaultSnapshotInterval = 10_000
)

// ErrHasMembers means that the data belongs to a cluster. A change on one server
// alone would make the servers different.
var ErrHasMembers = errors.New("replica: the data belongs to a cluster with other members")

// OpenSingle opens the database of a server that is the only member. The log is
// in the data directory dir.
func OpenSingle(db *engine.ObaDB, listener Listener, dir string, logger consensus.Logger) (*Store, error) {
	if err := startOver(db, dir, consensus.Member{ID: 1}); err != nil {
		return nil, err
	}
	id, err := soleMember(db)
	if err != nil {
		return nil, err
	}
	store, err := Open(db, listener, consensus.Config{
		ID:               id,
		LogPath:          filepath.Join(dir, LogFileName),
		Transport:        nowhere{},
		Logger:           logger,
		Bootstrap:        consensus.Members{{ID: id}},
		Heartbeat:        DefaultHeartbeat,
		SnapshotInterval: DefaultSnapshotInterval,
	})
	if err != nil {
		return nil, err
	}
	if store.SoleServer() == 0 { // The log can know members that the data does not know yet.
		return nil, errors.Join(ErrHasMembers, store.Close())
	}
	if err := errors.Join(finishRestore(dir), store.nameData()); err != nil {
		return nil, errors.Join(err, store.Close())
	}
	store.startKeeper()
	return store, nil
}

// soleMember returns the ID of the only member of the data. The last server of a
// former cluster keeps its ID, and new data gets 1.
func soleMember(db *engine.ObaDB) (uint64, error) {
	_, members, err := readState(func(name string) ([]byte, bool, error) { return db.Value(nil, name) })
	switch {
	case err != nil:
		return 0, err
	case len(members) == 0:
		return 1, nil
	case len(members) > 1:
		return 0, ErrHasMembers
	}
	return members[0].ID, nil
}

// nowhere is the network of a server without other members.
type nowhere struct{}

func (nowhere) Send(consensus.Member, consensus.Message) {}

func (nowhere) SendSnapshot(context.Context, consensus.Member, consensus.Message, io.WriterTo) error {
	return errors.New("replica: a single server sends no data")
}
