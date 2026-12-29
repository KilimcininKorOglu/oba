package storage

import (
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// Reader is the part of a storage engine that changes nothing.
type Reader interface {
	// Schema returns the present schema. Ask for it at each operation, because a
	// command can add definitions.
	Schema() *schema.Schema

	Begin() (any, error)
	Rollback(tx any) error
	Get(tx any, dn string) (*Entry, error)
	GetKey(tx any, key schema.Key) (*Entry, error)
	HasChildren(tx any, dn string) (bool, error)
	SearchByDN(tx any, baseDN string, scope Scope) Iterator
	SearchByFilter(tx any, baseDN string, scope Scope, f *filter.Filter) Iterator
	Stats() *EngineStats
}
