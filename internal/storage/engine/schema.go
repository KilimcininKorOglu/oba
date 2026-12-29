package engine

import (
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// SchemaValue is the name of the value that holds the own definitions of the
// operator, see schema.Merge.
const SchemaValue = "set/schema"

// Schema returns the present schema. It changes in the commit that changes the
// definitions, so do not keep it for another operation.
func (db *ObaDB) Schema() *schema.Schema { return db.schema.Load() }

// loadSchema builds the schema from the stored definitions.
func (db *ObaDB) loadSchema() error {
	own, _ := db.values.get(sessionTxID, SchemaValue)
	return db.useDefinitions(own)
}

func (db *ObaDB) useDefinitions(own []byte) error {
	built, err := buildSchema(own)
	if err != nil {
		return err
	}
	db.schema.Store(built)
	return nil
}

func buildSchema(own []byte) (*schema.Schema, error) {
	built, err := schema.WithDefinitions(own)
	if err != nil {
		return nil, fmt.Errorf("stored schema: %w", err)
	}
	return built, nil
}

// changedSchema returns the schema that a transaction leads to, or nil when the
// transaction does not change it.
func (db *ObaDB) changedSchema(txID uint64) (*schema.Schema, error) {
	for _, change := range db.values.changes(txID) {
		if change.state.DN == SchemaValue {
			return buildSchema(change.state.Data)
		}
	}
	return nil, nil
}
