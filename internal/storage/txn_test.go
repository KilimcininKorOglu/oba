package storage

import (
	"errors"
	"testing"
)

// recordingTransactor counts how each transaction ends.
type recordingTransactor struct {
	commits, rollbacks int
	rollbackErr        error
}

func (r *recordingTransactor) Begin() (any, error) { return 1, nil }

func (r *recordingTransactor) Commit(any) error {
	r.commits++
	return nil
}

func (r *recordingTransactor) Rollback(any) error {
	r.rollbacks++
	return r.rollbackErr
}

func TestTransactionEndsExactlyOnce(t *testing.T) {
	errFn := errors.New("fn failed")
	tests := []struct {
		name               string
		run                func(Transactor, func(any) error) error
		fnErr              error
		commits, rollbacks int
	}{
		{"view success", View, nil, 0, 1},
		{"view error", View, errFn, 0, 1},
		{"update success", Update, nil, 1, 0},
		{"update error", Update, errFn, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &recordingTransactor{}
			err := tt.run(db, func(any) error { return tt.fnErr })
			if err != tt.fnErr {
				t.Errorf("error = %v, want %v", err, tt.fnErr)
			}
			if db.commits != tt.commits || db.rollbacks != tt.rollbacks {
				t.Errorf("commits=%d rollbacks=%d, want %d and %d",
					db.commits, db.rollbacks, tt.commits, tt.rollbacks)
			}
		})
	}
}

func TestAbortReportsCauseAndRollbackError(t *testing.T) {
	cause := errors.New("cause")
	db := &recordingTransactor{rollbackErr: errors.New("disk full")}

	err := Abort(db, 1, cause)
	if !errors.Is(err, cause) {
		t.Errorf("%v does not hold the cause", err)
	}
	if !errors.Is(err, db.rollbackErr) {
		t.Errorf("%v does not hold the rollback error", err)
	}
}
