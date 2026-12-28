package storage

import (
	"errors"
	"fmt"
)

// Transactor starts and ends transactions. StorageEngine implements it.
type Transactor interface {
	Begin() (any, error)
	Commit(tx any) error
	Rollback(tx any) error
}

// Abort rolls back tx and returns cause. When the rollback fails too, the
// result holds both errors, so errors.Is still finds the cause.
func Abort(db Transactor, tx any, cause error) error {
	if err := db.Rollback(tx); err != nil {
		return errors.Join(cause, fmt.Errorf("storage: rollback failed: %w", err))
	}
	return cause
}

// View runs fn in a transaction that is always rolled back. Iterators that fn
// opens must be closed before fn returns.
func View(db Transactor, fn func(tx any) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	return Abort(db, tx, fn(tx))
}

// Update runs fn in a transaction that is committed when fn succeeds and rolled
// back when fn returns an error.
func Update(db Transactor, fn func(tx any) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return Abort(db, tx, err)
	}
	return db.Commit(tx)
}

// txIterator is an iterator that ends its transaction on Close.
type txIterator struct {
	Iterator
	db       Transactor
	tx       any
	closed   bool
	closeErr error
}

// NewTxIterator returns an iterator over inner that rolls tx back on Close.
// After Close, Error also reports a failed rollback.
func NewTxIterator(db Transactor, tx any, inner Iterator) Iterator {
	return &txIterator{Iterator: inner, db: db, tx: tx}
}

func (it *txIterator) Error() error {
	if it.closeErr != nil {
		return errors.Join(it.Iterator.Error(), it.closeErr)
	}
	return it.Iterator.Error()
}

func (it *txIterator) Close() {
	if it.closed {
		return
	}
	it.closed = true
	it.Iterator.Close()
	it.closeErr = Abort(it.db, it.tx, nil)
}
