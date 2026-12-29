package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// ErrLinkRequired is returned for the delete of an entry that another entry must
// name, such as the only member of a group.
var ErrLinkRequired = errors.New("backend: the entry is the only member of a group, or another entry cannot be without a link to it")

// linkAttributes hold the links that follow a moved entry and go with a deleted
// one. See "Links Between Entries" in docs/ldap-design.md. Each one has an index.
var linkAttributes = []string{"manager", "member", "owner", "roleoccupant", "secretary", "seealso", "uniquemember"}

// linkChange tells what becomes of a link to the name. Linked is false for a link
// that stays, and an empty text removes the link.
type linkChange func(name schema.DN) (text string, linked bool)

// linkedEntry is an entry with changed links.
type linkedEntry struct {
	stored *storage.Entry
	entry  *Entry
}

// linksTo returns the changed form of each entry that has a link to one of the
// names. Change decides about every link of these entries.
func (b *ObaBackend) linksTo(names []schema.DN, change linkChange) (map[schema.Key]linkedEntry, error) {
	linked := make(map[schema.Key]linkedEntry)
	for _, name := range names {
		var links []*filter.Filter
		for _, attribute := range linkAttributes {
			links = append(links, filter.NewEqualityFilter(attribute, []byte(name.String())))
		}
		err := b.scan(schema.DN{}, storage.ScopeSubtree, filter.NewOrFilter(links...), func(stored *storage.Entry) error {
			if _, done := linked[stored.Key]; done {
				return nil
			}
			if entry := convertFromStorageEntry(stored); b.changeLinks(entry, change) {
				linked[stored.Key] = linkedEntry{stored: stored, entry: entry}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return linked, nil
}

// changeLinks changes the links of an entry and tells if one was different.
func (b *ObaBackend) changeLinks(entry *Entry, change linkChange) bool {
	changed := false
	for name, before := range entry.Attributes {
		if base, _, _ := strings.Cut(name, ";"); !slices.Contains(linkAttributes, base) {
			continue
		}
		after := b.changedLinks(name, before, change)
		if slices.Equal(before, after) {
			continue
		}
		changed = true
		if entry.SetAttribute(name, after...); len(after) == 0 {
			entry.DeleteAttribute(name)
		}
	}
	return changed
}

// changedLinks returns the values of an attribute after the change. An entry can
// have a link to the new name already, and no two values are equal.
func (b *ObaBackend) changedLinks(attribute string, values []string, change linkChange) []string {
	key, seen := b.valueKeys(attribute), make(map[string]bool)
	var after []string
	for _, value := range values {
		if name, err := b.ParseDN(value); err == nil {
			if text, linked := change(name); linked {
				value = text
			}
		}
		if value == "" || seen[key(value)] {
			continue
		}
		seen[key(value)] = true
		after = append(after, value)
	}
	return after
}

// withLinks returns the operation together with the changes of the linked entries.
// They come first, while the entries still have their old names.
func (s *Session) withLinks(operation replica.Operation, linked map[schema.Key]linkedEntry, bindDN string) (replica.Operation, error) {
	if len(linked) == 0 {
		return operation, nil
	}
	var batch replica.Batch
	var required []linkedEntry
	for _, key := range slices.Sorted(maps.Keys(linked)) {
		link := linked[key]
		SetOperationalAttrs(link.entry, OpModify, bindDN)
		err := s.backend.checkLinked(link)
		if errors.Is(err, schema.ErrObjectClass) || errors.Is(err, ErrNotAllowedOnRDN) {
			required = append(required, link)
			continue
		}
		if err != nil {
			return nil, err
		}
		batch = append(batch, replica.Modify{Entry: convertToStorageEntry(link.entry)})
	}
	if len(required) > 0 {
		return nil, s.linkRequired(required)
	}
	return append(batch, operation), nil
}

func (b *ObaBackend) checkLinked(link linkedEntry) error {
	if err := b.checkNaming(convertFromStorageEntry(link.stored), link.entry); err != nil {
		return err
	}
	return b.checkEntry(link.entry)
}

// linkRequired names only the entries that the user may find.
func (s *Session) linkRequired(entries []linkedEntry) error {
	var names []string
	for _, entry := range entries {
		if s.show(entry.stored, nil, nil) != nil {
			names = append(names, entry.stored.DN)
		}
	}
	if len(names) == 0 {
		return ErrLinkRequired
	}
	return fmt.Errorf("%w: %s", ErrLinkRequired, strings.Join(names, "; "))
}
