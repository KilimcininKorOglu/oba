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
	"github.com/KilimcininKorOglu/oba/internal/storage"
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

// Schema returns the present schema.
func (s *Session) Schema() *schema.Schema { return s.backend.attributeTypes() }

// AddField adds an attribute to the schema of all servers. Only the administrator
// can do it.
func (s *Session) AddField(ctx context.Context, field schema.Field) error {
	definitions, err := s.Schema().FieldDefinitions(field)
	if err != nil {
		return err
	}
	return s.backend.submit(ctx, request{Action: schemaAction, User: s.bindDN, Schema: definitions})
}

// RemoveDefinition removes an own definition that no entry needs from the schema of
// all servers. Only the administrator can do it.
func (s *Session) RemoveDefinition(ctx context.Context, oid string) error {
	return s.backend.submit(ctx, request{Action: undefineAction, User: s.bindDN, Schema: []byte(oid)})
}

// changeSchema stores the changed definitions on the leader. No entry changes
// meanwhile, so each one is checked by the old or by the new schema.
func (b *ObaBackend) changeSchema(ctx context.Context, w replica.Writer, change func(stored []byte) ([]byte, error)) error {
	return backendError(w.WriteTree(ctx, func() (replica.Operation, error) {
		stored, _, err := b.store.Value(replica.SchemaName)
		if err != nil {
			return nil, err
		}
		changed, err := change(stored)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(changed, stored) {
			return nil, errUnchanged
		}
		return replica.Set{Name: replica.SchemaName, Value: changed}, nil
	}))
}

func (b *ObaBackend) addDefinitions(ctx context.Context, w replica.Writer, added []byte) error {
	return b.changeSchema(ctx, w, func(stored []byte) ([]byte, error) {
		return schema.Merge(stored, added, time.Now())
	})
}

func (b *ObaBackend) removeDefinition(ctx context.Context, w replica.Writer, oid string) error {
	return b.changeSchema(ctx, w, func(stored []byte) ([]byte, error) {
		left, err := schema.Remove(stored, oid, time.Now())
		if err != nil {
			return nil, err
		}
		without, err := schema.WithDefinitions(left)
		if err != nil {
			return nil, err
		}
		count, present := 0, b.attributeTypes()
		err = b.scan(schema.DN{}, storage.ScopeSubtree, nil, func(entry *storage.Entry) error {
			if present.Needs(without, entry.Attributes) {
				count++
			}
			return ctx.Err()
		})
		if err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, fmt.Errorf("%w, number of entries: %d", schema.ErrInUse, count)
		}
		return left, nil
	})
}
