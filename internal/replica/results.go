package replica

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// keptResults is the number of requests whose results are stored. All servers
// must use the same number, or they would answer a repeated request differently.
const keptResults = 10_000

// errDamagedResult means that a stored result cannot be read.
var errDamagedResult = errors.New("damaged result of a request")

// results holds the answers to the last requests, in the memory and as named
// values. The name of a value is the position of its command in the log.
type results struct {
	limit    int
	byID     map[RequestID]Refusal
	requests []request // sorted by position
}

type request struct {
	index uint64
	id    RequestID
}

func newResults(limit int) *results {
	return &results{limit: limit, byID: make(map[RequestID]Refusal)}
}

// The fixed width keeps the order of the names equal to the order of the log.
func resultName(index uint64) string { return fmt.Sprintf("%s%016x", requestPrefix, index) }

// load reads the results from the database.
func (r *results) load(db *engine.ObaDB) error {
	stored, err := db.Values(requestPrefix)
	if err != nil {
		return err
	}
	r.byID, r.requests = make(map[RequestID]Refusal, len(stored)), nil
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		value := stored[name]
		index, err := strconv.ParseUint(strings.TrimPrefix(name, requestPrefix), 16, 64)
		if err != nil || len(value) != len(RequestID{})+1 {
			return fmt.Errorf("%w: %s", errDamagedResult, name)
		}
		r.append(index, RequestID(value[:len(value)-1]), Refusal(value[len(value)-1]))
	}
	return nil
}

func (r *results) find(id RequestID) (Refusal, bool) {
	result, known := r.byID[id]
	return result, known
}

// store writes the result in the transaction of its command and removes the
// oldest one when the limit is reached.
func (r *results) store(db *engine.ObaDB, tx any, index uint64, id RequestID, result Refusal) error {
	err := db.SetValue(tx, resultName(index), append(id[:], byte(result)))
	if len(r.requests) < r.limit {
		return err
	}
	return errors.Join(err, db.DeleteValue(tx, resultName(r.requests[0].index)))
}

// keep follows store after the commit.
func (r *results) keep(index uint64, id RequestID, result Refusal) {
	if len(r.requests) >= r.limit {
		delete(r.byID, r.requests[0].id)
		r.requests = r.requests[1:]
	}
	r.append(index, id, result)
}

func (r *results) append(index uint64, id RequestID, result Refusal) {
	r.byID[id] = result
	r.requests = append(r.requests, request{index: index, id: id})
}
