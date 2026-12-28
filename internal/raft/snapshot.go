package raft

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// snapshotMagic starts every snapshot file.
const snapshotMagic = "OBASNAP1"

// snapshotHeaderSize is [magic:8][checksum:4][index:8][term:8].
const snapshotHeaderSize = len(snapshotMagic) + 4 + 8 + 8

var snapshotTable = crc32.MakeTable(crc32.Castagnoli)

// Snapshot is the state of the state machine after the entry Index. It replaces
// all log entries up to that one.
type Snapshot struct {
	Index uint64
	Term  uint64 // Term of the entry Index
	Data  []byte
}

// header returns the bytes before the data in the snapshot file. The checksum
// covers everything after it, so a damaged file never reaches the database.
func (s *Snapshot) header() []byte {
	position := binary.LittleEndian.AppendUint64(nil, s.Index)
	position = binary.LittleEndian.AppendUint64(position, s.Term)
	checksum := crc32.Update(crc32.Checksum(position, snapshotTable), snapshotTable, s.Data)

	header := binary.LittleEndian.AppendUint32([]byte(snapshotMagic), checksum)
	return append(header, position...)
}

// decodeSnapshot reads the content of a snapshot file. The data of the result
// shares the memory of raw.
func decodeSnapshot(raw []byte) (*Snapshot, error) {
	if len(raw) < snapshotHeaderSize || !bytes.HasPrefix(raw, []byte(snapshotMagic)) {
		return nil, fmt.Errorf("%w: no snapshot of %d bytes", ErrLogCorrupted, len(raw))
	}
	d := decoder{data: raw[len(snapshotMagic):]}
	checksum := d.uint32()
	if crc32.Checksum(d.data, snapshotTable) != checksum {
		return nil, fmt.Errorf("%w: the checksum of the snapshot is wrong", ErrLogCorrupted)
	}
	return &Snapshot{Index: d.uint64(), Term: d.uint64(), Data: d.data}, nil
}

// snapshotFile holds the latest snapshot of a node. Its path is empty for a node
// without a data directory, which stores nothing.
type snapshotFile struct {
	path string
}

func newSnapshotFile(dataDir string) snapshotFile {
	if dataDir == "" {
		return snapshotFile{}
	}
	return snapshotFile{path: filepath.Join(dataDir, "snapshot.dat")}
}

// save atomically replaces the snapshot.
func (f snapshotFile) save(s *Snapshot) error {
	if f.path == "" {
		return nil
	}
	return fsutil.WriteFile(f.path, s.header(), s.Data)
}

// load returns the snapshot, or nil when there is none.
func (f snapshotFile) load() (*Snapshot, error) {
	if f.path == "" {
		return nil, nil
	}
	_, snapshot, err := f.read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return snapshot, err
}

// read returns the content of the file, also decoded.
func (f snapshotFile) read() ([]byte, *Snapshot, error) {
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := decodeSnapshot(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", f.path, err)
	}
	return raw, snapshot, nil
}
