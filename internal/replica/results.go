package replica

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// keptResults is the number of requests whose results are stored. All servers
// must use the same number, or they would answer a repeated request differently.
const keptResults = 10_000

// errDamagedResult means that a stored result cannot be read.
var errDamagedResult = errors.New("damaged result of a request")

// results holds the answers to the last requests, in the memory and as named
// values. The name of a value is the position of its command in the log. Only the
// machine changes them, and find can run at any time.
type results struct {
	limit int

	mu        sync.RWMutex
	byID      map[RequestID]*keptResult
	requests  []*keptResult // sorted by position
	replySize int           // of all requests together
}

type keptResult struct {
	index  uint64
	id     RequestID
	result Refusal
	reply  []byte // See Answered. An old one is dropped before its result.
}

func newResults(limit int) *results {
	return &results{limit: limit, byID: make(map[RequestID]*keptResult)}
}

// The fixed width keeps the order of the names equal to the order of the log.
func resultName(index uint64) string { return fmt.Sprintf("%s%016x", requestPrefix, index) }

// encode returns the stored form: the ID, the result and the rest is the reply.
func (r *keptResult) encode() []byte {
	return slices.Concat(r.id[:], []byte{byte(r.result)}, r.reply)
}

// load reads the results from the database.
func (r *results) load(db *engine.ObaDB) error {
	stored, err := db.Values(requestPrefix)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byID, r.requests, r.replySize = make(map[RequestID]*keptResult, len(stored)), nil, 0
	const idSize = len(RequestID{})
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		value := stored[name]
		index, err := strconv.ParseUint(strings.TrimPrefix(name, requestPrefix), 16, 64)
		if err != nil || len(value) <= idSize {
			return fmt.Errorf("%w: %s", errDamagedResult, name)
		}
		r.append(keptResult{index: index, id: RequestID(value[:idSize]), result: Refusal(value[idSize]), reply: value[idSize+1:]})
	}
	return nil
}

func (r *results) find(id RequestID) (keptResult, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if answer, known := r.byID[id]; known {
		return *answer, true
	}
	return keptResult{}, false
}

// displaced returns what has to go for a new answer: the oldest answer when the
// limit is reached, and the answers that lose their reply.
func (r *results) displaced(added keptResult) (oldest *keptResult, silenced []*keptResult) {
	left, size := r.requests, r.replySize+len(added.reply)
	if len(left) >= r.limit {
		oldest, left = left[0], left[1:]
		size -= len(oldest.reply)
	}
	for _, answer := range left {
		if size <= MaxReplySize {
			break
		}
		if len(answer.reply) > 0 {
			silenced = append(silenced, answer)
			size -= len(answer.reply)
		}
	}
	return oldest, silenced
}

// store writes the answer in the transaction of its command and removes what it
// displaces.
func (r *results) store(db *engine.ObaDB, tx any, answer keptResult) error {
	err := db.SetValue(tx, resultName(answer.index), answer.encode())
	oldest, silenced := r.displaced(answer)
	for _, old := range silenced {
		bare := keptResult{id: old.id, result: old.result}
		err = errors.Join(err, db.SetValue(tx, resultName(old.index), bare.encode()))
	}
	if oldest != nil {
		err = errors.Join(err, db.DeleteValue(tx, resultName(oldest.index)))
	}
	return err
}

// keep follows store after the commit.
func (r *results) keep(answer keptResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	oldest, silenced := r.displaced(answer)
	for _, old := range silenced {
		r.replySize -= len(old.reply)
		old.reply = nil
	}
	if oldest != nil {
		r.replySize -= len(oldest.reply)
		delete(r.byID, oldest.id)
		r.requests = r.requests[1:]
	}
	r.append(answer)
}

func (r *results) append(answer keptResult) {
	r.byID[answer.id] = &answer
	r.requests = append(r.requests, &answer)
	r.replySize += len(answer.reply)
}
