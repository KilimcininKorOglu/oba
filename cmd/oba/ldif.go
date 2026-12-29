package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// storageOptions returns the options with which the server opens its database.
func storageOptions(cfg *config.Config) storage.EngineOptions {
	opts := storage.DefaultEngineOptions().
		WithPageSize(cfg.Storage.PageSize).
		WithCheckpointInterval(cfg.Storage.CheckpointInterval).
		WithCreateIfNotExists(true)
	if encryption := cfg.Security.Encryption; encryption.Enabled && encryption.KeyFile != "" {
		opts = opts.WithEncryptionKeyFile(encryption.KeyFile)
	}
	return opts
}

// exportOptions select what an LDIF file gets.
type exportOptions struct {
	base           string // The top entry, or all entries when it is empty
	userAttributes bool   // Only what a client can add to another server
	compress       bool
}

// exportLDIF writes the entries of the database to a new LDIF file. It changes nothing
// in the data directory.
func exportLDIF(cfg *config.Config, path string, options exportOptions) (stats *backup.BackupStats, err error) {
	dir := cfg.Storage.DataDir
	db, err := engine.Open(dir, storageOptions(cfg).WithDataDir(dir).WithCreateIfNotExists(false).WithReadOnly(true))
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	defer fsutil.CloseInto(&err, db)
	return backup.WriteLDIFFile(path, options.compress, func(l *backup.LDIFWriter) error {
		if err := writeOwnSchema(db.Schema(), l, options); err != nil {
			return err
		}
		return writeEntries(db, l, options)
	})
}

// writeOwnSchema writes the own definitions before the entries that need them. Another
// server takes its definitions in its own way.
func writeOwnSchema(s *schema.Schema, l *backup.LDIFWriter, options exportOptions) error {
	definitions := s.OwnDefinitions()
	if options.userAttributes || len(definitions) == 0 {
		return nil
	}
	attributes := []backup.LDIFAttribute{{Name: "objectClass", Value: []byte("subschema")}, {Name: "cn", Value: []byte("subschema")}}
	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		for _, text := range definitions[name] {
			attributes = append(attributes, backup.LDIFAttribute{Name: name, Value: []byte(text)})
		}
	}
	return l.WriteRecord(backend.SubschemaDN, attributes)
}

// ownSchema returns the definitions of a record of writeOwnSchema as a schema file.
func ownSchema(record backup.LDIFRecord) []byte {
	var text []byte
	for _, attribute := range record.Attributes {
		text = fmt.Appendf(text, "%s:: %s\n", attribute.Name, base64.StdEncoding.EncodeToString(attribute.Value))
	}
	return text
}

// writeEntries writes the entries, each one after its parent.
func writeEntries(db *engine.ObaDB, l *backup.LDIFWriter, options exportOptions) error {
	entries := db.SearchByDN(nil, options.base, storage.ScopeSubtree)
	defer entries.Close()
	found := false
	for entries.Next() {
		found = true
		entry := entries.Entry()
		if err := l.Write(entry.DN, exportedAttributes(db.Schema(), entry, options.userAttributes)); err != nil {
			return err
		}
	}
	if err := entries.Error(); err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("there is no entry %q", options.base)
	}
	return nil
}

// exportedAttributes returns the attributes with the names of the schema, the object
// classes first.
func exportedAttributes(s *schema.Schema, entry *storage.Entry, onlyUser bool) []backup.LDIFAttribute {
	place := func(name string) string {
		if name == objectClassAttr {
			return ""
		}
		return name
	}
	names := slices.SortedFunc(maps.Keys(entry.Attributes), func(a, b string) int { return cmp.Compare(place(a), place(b)) })
	var attributes []backup.LDIFAttribute
	for _, stored := range names {
		name := stored
		if description, known := s.Describe(stored); known {
			if name = description.String(); onlyUser && description.Type.IsOperational() {
				continue
			}
		}
		if stored == replica.ChangeIndexAttribute { // It means nothing in other data.
			continue
		}
		for _, value := range entry.Attributes[stored] {
			attributes = append(attributes, backup.LDIFAttribute{Name: name, Value: value})
		}
	}
	return attributes
}

// importLDIF creates the database of the data directory from an LDIF file and returns
// the number of entries. It builds the database in a directory of its own, so a file
// with an error changes nothing.
func importLDIF(cfg *config.Config, path string, options backup.LDIFOptions) (entries int, err error) {
	dir := cfg.Storage.DataDir
	if err := backup.CheckNoDatabase(dir); err != nil {
		return 0, err
	}
	if err := fsutil.MkdirAll(dir); err != nil {
		return 0, err
	}
	building, err := os.MkdirTemp(dir, ".restore-")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(building)) }()
	if entries, err = buildDatabase(cfg, building, path, options); err != nil {
		return 0, err
	}
	return entries, backup.InstallDatabase(building, dir)
}

// buildDatabase creates a database with the entries. They go through the replicated log
// of a single server, the only way to write.
func buildDatabase(cfg *config.Config, dir, path string, options backup.LDIFOptions) (entries int, err error) {
	db, err := engine.Open(dir, storageOptions(cfg).WithDataDir(dir))
	if err != nil {
		return 0, fmt.Errorf("failed to create the database: %w", err)
	}
	defer fsutil.CloseInto(&err, db)
	feed := backend.NewChangeFeed()
	store, err := replica.OpenSingle(db, feed, dir, logging.NewNop())
	if err != nil {
		return 0, fmt.Errorf("failed to open the replicated log: %w", err)
	}
	defer fsutil.CloseInto(&err, store)
	be := backend.NewBackend(store, feed, nil)
	defer be.Close()

	ctx := context.Background()
	if file := cfg.Directory.SchemaFile; file != "" {
		definitions, err := readDefinitionsFile(file)
		if err != nil {
			return 0, err
		}
		if err := be.AddDefinitions(ctx, definitions); err != nil {
			return 0, fmt.Errorf("schema file %s: %w", file, err)
		}
	}
	restore, err := be.NewRestore(cfg.Directory.BaseDN)
	if err != nil {
		return 0, err
	}
	err = backup.ReadLDIFFile(path, options, func(record backup.LDIFRecord) error {
		if strings.EqualFold(record.DN, backend.SubschemaDN) {
			return be.AddDefinitions(ctx, ownSchema(record))
		}
		return restore.Add(ctx, entryOf(record))
	})
	if err != nil {
		return 0, err
	}
	return restore.Finish(ctx)
}

func entryOf(record backup.LDIFRecord) *backend.Entry {
	entry := backend.NewEntry(record.DN)
	for _, attribute := range record.Attributes {
		entry.AddAttributeValue(attribute.Name, string(attribute.Value))
	}
	return entry
}
