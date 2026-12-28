package storage

import "github.com/KilimcininKorOglu/oba/internal/filter"

// Reader is the part of a storage engine that changes nothing.
type Reader interface {
	Begin() (any, error)
	Rollback(tx any) error
	Get(tx any, dn string) (*Entry, error)
	HasChildren(tx any, dn string) (bool, error)
	SearchByDN(tx any, baseDN string, scope Scope) Iterator
	SearchByFilter(tx any, baseDN string, scope Scope, f *filter.Filter) Iterator
	Stats() *EngineStats
}
