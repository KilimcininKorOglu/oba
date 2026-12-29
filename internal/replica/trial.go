package replica

import (
	"fmt"
	"math"
)

// StepError tells which part of a change failed, counted from 0. It keeps this on
// the way between two servers.
type StepError struct {
	Step int
	Err  error
}

func (e *StepError) Error() string { return e.Err.Error() }

// Unwrap returns the reason.
func (e *StepError) Unwrap() error { return e.Err }

// Try does operations and always takes them back, so that a Batch can be built
// whose later operations depend on the earlier ones. Fn reads through tx what the
// operations left. Do fails with the Refusal that the Batch would get, and fn must
// end then. Call it within the build of a WriteTree. No command is applied until fn
// ends, so it must not wait for one.
func (m *Machine) Try(fn func(tx any, do func(Operation) error) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.damaged != nil {
		return m.damaged
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	// The place in the log is not known yet. The longest number makes the entries at
	// least as large as they will be, so the Batch cannot fail at the size limit.
	c := &change{db: m.db, tx: tx, index: math.MaxUint64}
	err = fn(tx, func(operation Operation) error {
		err := operation.apply(c)
		if refusal, known := refusalOf(err); known {
			return refusal
		}
		return err
	})
	if undoErr := m.db.Rollback(tx); undoErr != nil {
		// The next command stops the server, because its data differs from the others.
		m.damaged = fmt.Errorf("take back a trial: %w", undoErr)
		return m.damaged
	}
	return err
}
