package backend

import (
	"errors"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// SubschemaDN names the entry that shows the schema to the clients (RFC 4512,
// 4.2). The server makes it from the present schema and stores nothing.
const SubschemaDN = "cn=subschema"

const (
	attrSubschemaSubentry = "subschemasubentry"
	attrEntryDN           = "entrydn"
)

// ErrReadOnlyEntry is returned for a change of the subschema entry. See Session.AddField
// for the way to change the schema.
var ErrReadOnlyEntry = errors.New("backend: only the server changes the entry " + SubschemaDN)

// computedAttributes returns the attributes that the server makes for each request
// and does not store: the name of the entry (RFC 5020) and that of its schema
// (RFC 4512, 4.2).
func computedAttributes(dn string) map[string]string {
	return map[string]string{attrEntryDN: dn, attrSubschemaSubentry: SubschemaDN}
}

func (b *ObaBackend) subschema() *storage.Entry {
	types := b.attributeTypes()
	entry := storage.NewEntry(SubschemaDN)
	entry.Key = SubschemaDN // Equal to the DN, which has the canonical spelling.
	set := func(name string, values ...string) {
		stored := make([][]byte, len(values))
		for i, value := range values {
			stored[i] = []byte(value)
		}
		entry.Attributes[strings.ToLower(name)] = stored
	}
	set(attrObjectClass, "top", "subentry", "subschema")
	set(attrStructuralClass, "subentry")
	set("cn", "subschema")
	set("subtreeSpecification", "{}")
	set(AttrCreateTimestamp, types.Created())
	set(AttrModifyTimestamp, types.Modified())
	for name, texts := range types.Definitions() {
		set(name, texts...)
	}
	return entry
}

// getShown returns an entry that a client can read: a stored one or the
// subschema.
func (b *ObaBackend) getShown(key schema.Key) (*storage.Entry, error) {
	if key == SubschemaDN {
		return b.subschema(), nil
	}
	return b.getStored(key)
}

// scanShown is scanIn with the subschema, which is no part of the directory tree.
// So only a search of the entry itself finds it (RFC 3672, 3).
func (b *ObaBackend) scanShown(txn any, base schema.DN, scope storage.Scope, f *filter.Filter, visit func(*storage.Entry) error) error {
	if base.Key() != SubschemaDN {
		return b.scanIn(txn, base, scope, f, visit)
	}
	if scope != storage.ScopeBase {
		return nil
	}
	return visit(b.subschema())
}

// checkTarget refuses a request with an invalid DN and one that would change the
// subschema.
func (b *ObaBackend) checkTarget(r *request) error {
	targets := []string{r.DN}
	if r.Entry != nil {
		targets = append(targets, r.Entry.DN)
	}
	if r.Move != nil {
		targets = append(targets, r.Move.DN)
	}
	for _, target := range targets {
		name, err := b.ParseDN(target)
		if err != nil {
			return err
		}
		if name.Key() == SubschemaDN {
			return ErrReadOnlyEntry
		}
	}
	return nil
}
