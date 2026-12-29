package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

const (
	attrObjectClass     = "objectclass"
	attrStructuralClass = "structuralobjectclass"
)

// ErrStructuralClass is returned when a change would give an entry another
// structural object class (RFC 4512, 2.4.2).
var ErrStructuralClass = errors.New("backend: the structural object class of an entry cannot change")

// attributeTypes returns the present schema.
func (b *ObaBackend) attributeTypes() *schema.Schema { return b.data.Schema() }

// checkEntry checks an entry against the placement rules and the schema. It adds
// the missing superior classes and sets the structural class, so convert the
// entry only after it.
func (b *ObaBackend) checkEntry(entry *Entry) error {
	classes, err := b.attributeTypes().Classes(entry.GetAttribute(attrObjectClass))
	if err != nil {
		return err
	}
	name, err := b.entryName(entry.DN)
	if err != nil {
		return err
	}
	if err := checkPlacement(name.Key(), classes); err != nil {
		return err
	}
	structural := classes.Structural.CanonicalName()
	if before := entry.GetFirstAttribute(attrStructuralClass); before != "" && !strings.EqualFold(before, structural) {
		return fmt.Errorf("%w: it is %s, not %s", ErrStructuralClass, before, structural)
	}
	entry.SetAttribute(attrStructuralClass, structural)
	entry.SetAttribute(attrObjectClass, classes.Values...)
	if err := classes.Check(entry.Attributes); err != nil {
		return err
	}
	return checkReferences(entry)
}

// AddDefinitions adds the definitions of a schema file to the schema of all
// servers. It waits until the leader stored them.
func (b *ObaBackend) AddDefinitions(ctx context.Context, definitions []byte) error {
	return b.submit(ctx, request{Action: schemaAction, Own: true, Schema: definitions})
}

// addDefinitions stores the definitions on the leader. No entry changes
// meanwhile, so each one is checked by the old or by the new schema.
func (b *ObaBackend) addDefinitions(ctx context.Context, w replica.Writer, added []byte) error {
	return backendError(w.WriteTree(ctx, func() (replica.Operation, error) {
		stored, _, err := b.store.Value(replica.SchemaName)
		if err != nil {
			return nil, err
		}
		merged, err := schema.Merge(stored, added, time.Now())
		if err != nil {
			return nil, err
		}
		if bytes.Equal(merged, stored) {
			return nil, errUnchanged
		}
		return replica.Set{Name: replica.SchemaName, Value: merged}, nil
	}))
}
