package backend

import (
	"errors"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// SubschemaDN names the entry that shows the schema to the clients (RFC 4512,
// 4.2). The server makes it from the present schema and stores nothing.
const SubschemaDN = "cn=subschema"

const attrSubschemaSubentry = "subschemasubentry"

// ErrReadOnlyEntry is returned for a change of the subschema entry. Definitions
// come only from the schema file.
var ErrReadOnlyEntry = errors.New("backend: only the server changes the entry " + SubschemaDN)

// isSubschema tells if dn is a spelling of SubschemaDN.
func (b *ObaBackend) isSubschema(dn string) bool {
	// This runs for each entry of a search. A name with one part has no comma.
	if dn == "" || strings.Contains(dn, ",") {
		return false
	}
	key, valid := b.attributeTypes().NameKey(dn)
	return valid && key == SubschemaDN
}

func (b *ObaBackend) subschema() *storage.Entry {
	types := b.attributeTypes()
	entry := storage.NewEntry(SubschemaDN)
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
	set(AttrEntryDN, SubschemaDN)
	set(AttrCreateTimestamp, types.Created())
	set(AttrModifyTimestamp, types.Modified())
	for name, texts := range types.Definitions() {
		set(name, texts...)
	}
	return entry
}

// getShown returns an entry that a client can read: a stored one or the
// subschema.
func (b *ObaBackend) getShown(dn string) (*storage.Entry, error) {
	if b.isSubschema(dn) {
		return b.subschema(), nil
	}
	return b.getStored(dn)
}

// scanShown is scan with the subschema, which is no part of the directory tree.
// So only a search of the entry itself finds it (RFC 3672, 3).
func (b *ObaBackend) scanShown(baseDN string, scope storage.Scope, f *filter.Filter, visit func(*storage.Entry) error) error {
	if !b.isSubschema(baseDN) {
		return b.scan(baseDN, scope, f, visit)
	}
	if scope != storage.ScopeBase {
		return nil
	}
	return visit(b.subschema())
}

// checkTarget refuses a request that would change the subschema.
func (b *ObaBackend) checkTarget(r *request) error {
	targets := []string{r.DN}
	if r.Entry != nil {
		targets = append(targets, r.Entry.DN)
	}
	if r.Move != nil {
		targets = append(targets, r.Move.DN)
	}
	if slices.ContainsFunc(targets, b.isSubschema) {
		return ErrReadOnlyEntry
	}
	return nil
}
