package consensus

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"

	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// The log file is a header and records. One record holds all changes of one
// sync, so a crash keeps all of them or none.
//
//	header: magic (8 bytes), salt (8 bytes)
//	record: length of the body (4), checksum of the length (4), checksum of the
//	        body (4), body
//
// Each checksum also covers the salt and the place of the record. So a value in
// the directory that looks like a record cannot pass for one.

// ErrLogDamaged means that the log lost a record that was on the disk before.
var ErrLogDamaged = errors.New("consensus: the log file is damaged")

const (
	logMagic       = "OBARAFT1"
	logHeaderSize  = 16
	recordHeadSize = 12
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// logSalt makes the checksums of one file unique.
type logSalt [8]byte

func (s logSalt) checksum(offset int, data []byte) uint32 {
	var place [8]byte
	binary.LittleEndian.PutUint64(place[:], uint64(offset)) // #nosec G115 -- an offset is never negative
	sum := crc32.Update(crc32.Checksum(s[:], castagnoli), castagnoli, place[:])
	return crc32.Update(sum, castagnoli, data)
}

// record returns a record for the place offset.
func (s logSalt) record(offset int, body []byte) ([]byte, error) {
	if uint64(len(body)) > 1<<32-1 {
		return nil, fmt.Errorf("consensus: a log record of %d bytes is too large", len(body))
	}
	head := make([]byte, recordHeadSize, recordHeadSize+len(body))
	binary.LittleEndian.PutUint32(head, uint32(len(body))) // #nosec G115 -- checked above
	binary.LittleEndian.PutUint32(head[4:], s.checksum(offset, head[:4]))
	binary.LittleEndian.PutUint32(head[8:], s.checksum(offset, body))
	return append(head, body...), nil
}

// body returns the body of the record at offset, or false when there is no
// complete record.
func (s logSalt) body(file []byte, offset int) ([]byte, bool) {
	if len(file)-offset < recordHeadSize {
		return nil, false
	}
	head := file[offset : offset+recordHeadSize]
	size := binary.LittleEndian.Uint32(head)
	rest := file[offset+recordHeadSize:]
	if binary.LittleEndian.Uint32(head[4:]) != s.checksum(offset, head[:4]) || uint64(size) > uint64(len(rest)) {
		return nil, false
	}
	body := rest[:size]
	return body, binary.LittleEndian.Uint32(head[8:]) == s.checksum(offset, body)
}

// newLogFile returns the content of a file that holds only stored.
func newLogFile(stored *Stored) ([]byte, logSalt, error) {
	var salt logSalt
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, salt, err
	}
	members, err := json.Marshal(stored.Members)
	if err != nil {
		return nil, salt, err
	}
	var w wire.Writer
	w.Uint(stored.Base.Index)
	w.Uint(stored.Base.Term)
	w.Bytes(members)
	writeChange(&w, &stored.HardState, stored.Entries)

	record, err := salt.record(logHeaderSize, w.Data())
	if err != nil {
		return nil, salt, err
	}
	return bytes.Join([][]byte{[]byte(logMagic), salt[:], record}, nil), salt, nil
}

// logChange returns the body of the record for a piece of work.
func logChange(work *Work) []byte {
	var w wire.Writer
	writeChange(&w, work.HardState, work.Entries)
	return w.Data()
}

func writeChange(w *wire.Writer, hard *HardState, entries []Entry) {
	w.Bool(hard != nil)
	if hard != nil {
		w.Uint(hard.Term)
		w.Uint(hard.Vote)
	}
	writeEntries(w, entries)
}

func writeEntries(w *wire.Writer, entries []Entry) {
	w.Count(len(entries))
	for _, entry := range entries {
		w.Uint(entry.Index)
		w.Uint(entry.Term)
		w.Byte(byte(entry.Kind))
		w.Bytes(entry.Data)
	}
}

func readEntries(r *wire.Reader) []Entry {
	entries := make([]Entry, r.Count())
	for i := range entries {
		entries[i] = Entry{Index: r.Uint(), Term: r.Uint(), Kind: EntryKind(r.Byte()), Data: r.Bytes()}
	}
	return entries
}

// readLogFile returns what a log file holds. When a crash interrupted the last
// write, torn is true and the last record does not count: no node confirmed it.
func readLogFile(file []byte) (stored *Stored, salt logSalt, torn bool, err error) {
	if len(file) <= logHeaderSize || string(file[:len(logMagic)]) != logMagic {
		return nil, salt, false, fmt.Errorf("%w: it does not start like a log", ErrLogDamaged)
	}
	copy(salt[:], file[len(logMagic):logHeaderSize])

	stored = &Stored{}
	for offset := logHeaderSize; offset < len(file); {
		body, complete := salt.body(file, offset)
		if !complete {
			// The file came into being as a whole, so its first record cannot be torn.
			if offset == logHeaderSize || salt.recordAfter(file, offset) {
				return nil, salt, false, fmt.Errorf("%w: the record at %d is not readable", ErrLogDamaged, offset)
			}
			return stored, salt, true, nil
		}
		if err := stored.replay(body, offset == logHeaderSize); err != nil {
			return nil, salt, false, fmt.Errorf("%w: record at %d: %w", ErrLogDamaged, offset, err)
		}
		offset += recordHeadSize + len(body)
	}
	return stored, salt, false, nil
}

// recordAfter tells if a complete record follows. Each record is written after
// the one before is on the disk, so the damage is then no interrupted write.
func (s logSalt) recordAfter(file []byte, offset int) bool {
	for offset++; offset < len(file); offset++ {
		if _, complete := s.body(file, offset); complete {
			return true
		}
	}
	return false
}

// replay adds the content of a record.
func (s *Stored) replay(body []byte, first bool) error {
	r := wire.NewReader(body)
	if first {
		s.Base = Position{Index: r.Uint(), Term: r.Uint()}
		members, err := decodeMembers(r.Bytes())
		if err != nil {
			return err
		}
		s.Members = members
	}
	if r.Bool() {
		s.HardState = HardState{Term: r.Uint(), Vote: r.Uint()}
	}
	entries := readEntries(r)
	if err := r.Done(); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	start, end := s.Base.Index+1, s.Base.Index+uint64(len(s.Entries))+1
	if index := entries[0].Index; index < start || index > end {
		return fmt.Errorf("entry %d does not follow the entries %d to %d", index, start, end-1)
	}
	// Entries replace the ones from the first index on.
	s.Entries = append(s.Entries[:entries[0].Index-start], entries...)
	return nil
}
