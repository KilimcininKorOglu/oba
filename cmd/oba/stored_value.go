package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

// Names of the replicated values that the server keeps.
const (
	settingsValue = "settings"
	aclValue      = "acl"
	tokenKeyValue = "token-key"
)

const tokenKeySize = 32

// createTokenKey stores a random key for the tokens of the REST API, if there is
// none. All servers share it, so a login on one server is valid on each of them.
func createTokenKey(store *replica.Store) error {
	return storedValue{store, tokenKeyValue}.Replace(func(stored []byte) ([]byte, error) {
		if len(stored) > 0 {
			return stored, nil
		}
		key := make([]byte, tokenKeySize)
		_, err := rand.Read(key)
		return key, err
	})
}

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

// Handle implements value.Store.
func (v storedValue) Handle(handler value.Handler) func(change []byte) error {
	v.store.Handle(v.name, replica.Service{
		Run: func(ctx context.Context, w replica.Writer, change []byte) error {
			err := v.replace(ctx, w, func(stored []byte) ([]byte, error) { return handler.Apply(stored, change) })
			if err != nil {
				return err
			}
			return handler.Refresh()
		},
		Errors: handler.Errors,
	})
	return func(change []byte) error {
		_, err := v.store.Submit(context.Background(), v.name, change)
		return err
	}
}

// Replace implements value.Store.
func (v storedValue) Replace(build func(stored []byte) ([]byte, error)) error {
	return v.replace(context.Background(), v.store, build)
}

// replace stores what build makes of the value. An equal value adds nothing to
// the log.
func (v storedValue) replace(ctx context.Context, w replica.Writer, build func(stored []byte) ([]byte, error)) error {
	err := w.Write(ctx, v.name, func() (replica.Operation, error) {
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
