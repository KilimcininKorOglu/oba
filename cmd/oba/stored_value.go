package main

import (
	"bytes"
	"context"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

// Names of the replicated values that the server keeps.
const (
	settingsValue = "settings"
	aclValue      = "acl"
)

// errSameValue ends a write that would store the present value again.
var errSameValue = errors.New("the value is already stored")

// storedValue is a value.Store in the replicated database.
type storedValue struct {
	store *replica.Store
	name  string
}

var _ value.Store = storedValue{}

// Value implements value.Store.
func (v storedValue) Value() ([]byte, error) {
	data, _, err := v.store.Value(v.name)
	return data, err
}

// SoleServer implements value.Store.
func (v storedValue) SoleServer() uint64 { return v.store.SoleServer() }

// Replace implements value.Store. An equal value adds nothing to the log.
func (v storedValue) Replace(build func(stored []byte) ([]byte, error)) error {
	err := v.store.Write(context.Background(), v.name, func() (replica.Operation, error) {
		before, err := v.Value()
		if err != nil {
			return nil, err
		}
		after, err := build(before)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(before, after) {
			return nil, errSameValue
		}
		return replica.Set{Name: v.name, Value: after}, nil
	})
	if errors.Is(err, errSameValue) {
		return nil
	}
	return err
}
