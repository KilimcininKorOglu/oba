package consensus

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func entry(index, term uint64, data string) Entry {
	return Entry{Index: index, Term: term, Data: []byte(data)}
}

func baseState() *Stored {
	return &Stored{
		HardState: HardState{Term: 3, Vote: 2},
		Base:      Position{Index: 10, Term: 2},
		Members:   Members{{ID: 1, Addr: "a:1"}, {ID: 2, Addr: "b:1", Learner: true}},
		Entries:   []Entry{entry(11, 3, "one")},
	}
}

// reopen reads the log at path as a node does at start.
func reopen(t *testing.T, path string) *Stored {
	t.Helper()
	log, stored, err := OpenLog(path)
	testutil.NoError(t, err)
	testutil.NoError(t, log.Close())
	return stored
}

func checkStored(t *testing.T, got, want *Stored) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stored\n%+v, want\n%+v", got, want)
	}
}

// writtenLog writes three records and returns the size after each of them.
func writtenLog(t *testing.T) (path string, sizes []int, states []*Stored) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "raft.log")
	log, err := CreateLog(path, baseState())
	testutil.NoError(t, err)
	defer testutil.Close(t, log)

	second := baseState()
	second.Entries = append(second.Entries, entry(12, 3, "two"), entry(13, 3, "three"))
	testutil.NoError(t, log.Append(&Work{Entries: second.Entries[1:]}))
	sizes = append(sizes, log.Size())

	// The leader of term 4 replaces the entries from 12 on.
	third := baseState()
	third.HardState = HardState{Term: 4}
	third.Entries = append(third.Entries, entry(12, 4, "other"))
	testutil.NoError(t, log.Append(&Work{HardState: &third.HardState, Entries: third.Entries[1:]}))
	return path, append(sizes, log.Size()), []*Stored{baseState(), second, third}
}

func TestLogFileComesBack(t *testing.T) {
	path, sizes, states := writtenLog(t)
	info, err := os.Stat(path)
	testutil.NoError(t, err)
	testutil.Equal(t, "size", int(info.Size()), sizes[1])
	checkStored(t, reopen(t, path), states[2])
}

func TestLogFileReplaceForgetsOldEntries(t *testing.T) {
	path, sizes, _ := writtenLog(t)
	log, _, err := OpenLog(path)
	testutil.NoError(t, err)
	want := &Stored{HardState: HardState{Term: 5, Vote: 1}, Base: Position{Index: 12, Term: 4}, Members: Members{{ID: 1, Addr: "a:1"}}}
	testutil.NoError(t, log.Replace(want))
	testutil.Equal(t, "smaller file", log.Size() < sizes[1], true)
	want.Entries = []Entry{entry(13, 5, "next")}
	testutil.NoError(t, log.Append(&Work{Entries: want.Entries}))
	testutil.NoError(t, log.Close())
	checkStored(t, reopen(t, path), want)
}

// A crash can cut the last write at each byte, and the disk can fill the rest
// with zeros. All records before it must come back, and the log must go on.
func TestTornWriteKeepsEarlierRecords(t *testing.T) {
	path, sizes, states := writtenLog(t)
	content, err := os.ReadFile(path)
	testutil.NoError(t, err)
	for size := sizes[0]; size < sizes[1]; size++ {
		for _, zeros := range []int{0, sizes[1] - size} {
			torn := append(content[:size:size], make([]byte, zeros)...)
			testutil.NoError(t, os.WriteFile(path, torn, 0o600))
			checkStored(t, reopen(t, path), states[1])
			checkStored(t, reopen(t, path), states[1])
		}
	}
	log, _, err := OpenLog(path)
	testutil.NoError(t, err)
	testutil.NoError(t, log.Append(&Work{HardState: &states[2].HardState, Entries: states[2].Entries[1:]}))
	testutil.NoError(t, log.Close())
	checkStored(t, reopen(t, path), states[2])
}

// Damage before the last record hits what the node confirmed. To go on without
// it would lose changes, so the node must not start, and the file must stay.
func TestDamagedLogIsRefused(t *testing.T) {
	path, sizes, _ := writtenLog(t)
	content, err := os.ReadFile(path)
	testutil.NoError(t, err)
	for i := range sizes[0] {
		damaged := append([]byte(nil), content...)
		damaged[i] ^= 0x40
		testutil.NoError(t, os.WriteFile(path, damaged, 0o600))
		if _, _, err := OpenLog(path); !errors.Is(err, ErrLogDamaged) {
			t.Errorf("byte %d changed: %v, want ErrLogDamaged", i, err)
		}
		after, err := os.ReadFile(path)
		testutil.NoError(t, err)
		testutil.Equal(t, "file unchanged", string(after) == string(damaged), true)
	}
	for size := range logHeaderSize + recordHeadSize {
		testutil.NoError(t, os.WriteFile(path, content[:size], 0o600))
		if _, _, err := OpenLog(path); !errors.Is(err, ErrLogDamaged) {
			t.Errorf("%d bytes: %v, want ErrLogDamaged", size, err)
		}
	}
}

// A user can store any value, also one that looks like a record. In a torn
// write it must not look like a record that follows.
func TestStoredValueCannotImitateRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "raft.log")
	log, err := CreateLog(path, baseState())
	testutil.NoError(t, err)
	// The attacker knows the format and the place, but not the salt of the file.
	fake := func(place int) []byte {
		return testutil.Must(logSalt{}.record(place, logChange(&Work{Entries: []Entry{entry(12, 3, "fake")}})))(t)
	}
	value := string(fake(0)) + "end"
	before := bytes.Index(logChange(&Work{Entries: []Entry{entry(12, 3, value)}}), []byte(value))
	value = string(fake(log.Size()+recordHeadSize+before)) + "end"
	testutil.NoError(t, log.Append(&Work{Entries: []Entry{entry(12, 3, value)}}))
	testutil.NoError(t, log.Close())
	testutil.NoError(t, os.Truncate(path, int64(log.Size()-1)))
	checkStored(t, reopen(t, path), baseState())
}

// After a failed write nobody knows what is on the disk.
func TestLogFileStaysFailed(t *testing.T) {
	path, _, states := writtenLog(t)
	log, _, err := OpenLog(path)
	testutil.NoError(t, err)
	testutil.NoError(t, log.file.Close())
	work := &Work{Entries: []Entry{entry(13, 4, "lost")}}
	first := log.Append(work)
	if first == nil {
		t.Fatal("Append on a broken file succeeded")
	}
	testutil.NoError(t, log.open())
	for name, err := range map[string]error{"Append": log.Append(work), "Replace": log.Replace(baseState())} {
		if !errors.Is(err, first) {
			t.Errorf("%s after a failed write = %v, want the first error", name, err)
		}
	}
	testutil.NoError(t, log.Close())
	checkStored(t, reopen(t, path), states[2])
}
