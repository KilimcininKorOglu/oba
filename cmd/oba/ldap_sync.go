package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// syncView gives clients the content of which they keep a copy (RFC 4533).
type syncView struct {
	backend *backend.ObaBackend
}

// Changed implements server.SyncBackend.
func (v syncView) Changed() <-chan struct{} { return v.backend.Changed() }

// Open implements server.SyncBackend.
func (v syncView) Open(req *ldap.SearchRequest, control *server.SyncControl) server.SyncContent {
	content := &syncContent{backend: v.backend, req: *req, selection: v.backend.Select(req.Attributes...)}
	// The backend adds the base, the scope and the user. The base can be an alias.
	var options []byte
	options, content.err = json.Marshal(struct {
		Aliases    ldap.DerefAliases
		TypesOnly  bool
		Filter     *ldap.SearchFilter
		Attributes []string
	}{req.DerefAliases, req.TypesOnly, req.Filter, req.Attributes})
	content.found = backend.NewSyncContent(backend.SyncRequest{
		Scope:     storage.Scope(req.Scope),
		Filter:    convertSearchFilter(req.Filter),
		SizeLimit: req.SizeLimit,
		TimeLimit: time.Duration(req.TimeLimit) * time.Second,
		Follow:    control.Persist,
		Reload:    control.ReloadHint,
		Options:   options,
	}, control.Cookie)
	return content
}

type syncContent struct {
	backend   *backend.ObaBackend
	req       ldap.SearchRequest
	selection *backend.Selection
	err       error // Why the request cannot be answered
	found     *backend.SyncContent
}

// Next implements server.SyncContent.
func (c *syncContent) Next(ctx context.Context) (*server.SyncChanges, *server.OperationResult) {
	if c.err != nil {
		return nil, operationResult(c.err)
	}
	session := sessionOf(c.backend, c.req.Options)
	req := c.req // The base can be an alias, whose target can change.
	base, refused := findBase(ctx, session, &req)
	if refused != nil {
		return nil, refused
	}
	c.req.Options.Assertion = nil // It was a condition for the start.

	found, err := c.found.Next(ctx, session, base.DN)
	if err == nil && found.IsEmpty() {
		err = checkBase(ctx, session, base)
	}
	changes := c.convert(found)
	if err != nil {
		return changes, resultFor(session, req.BaseObject, err)
	}
	return changes, nil
}

func (c *syncContent) convert(found *backend.SyncChanges) *server.SyncChanges {
	if found == nil {
		return nil
	}
	changes := &server.SyncChanges{Deletes: found.Deletes, Cookie: found.Cookie}
	for _, item := range found.Changed {
		entry := server.SyncEntry{ID: item.ID, References: item.References, Known: item.Known}
		if item.Entry != nil {
			entry.Entry = searchEntry(item.Entry, c.selection, c.req.TypesOnly)
		}
		changes.Changed = append(changes.Changed, entry)
	}
	for _, id := range found.Same {
		changes.Same = append(changes.Same, id)
	}
	for _, id := range found.Gone {
		changes.Gone = append(changes.Gone, id)
	}
	return changes
}
