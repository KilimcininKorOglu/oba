package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// schemaRetryInterval is the pause before a server without a leader sends its
// definitions again.
const schemaRetryInterval = time.Second

// setupSchemaFile reads the own definitions of the operator, if there are any, and
// prepares the watch of their file. The watch comes first, so that it sees each change
// after the read.
func (s *LDAPServer) setupSchemaFile() (err error) {
	path := s.config.Directory.SchemaFile
	if path == "" {
		return nil
	}
	s.schemaWatcher, err = config.NewConfigWatcher(&config.WatcherConfig{
		FilePath: path,
		OnChange: func() error {
			definitions, err := readDefinitionsFile(path)
			if err == nil {
				s.addDefinitions(definitions)
			}
			return err
		},
		OnError: func(err error) {
			s.logger.WithSource("system").Error("schema file not loaded, the stored schema stays", "error", err)
		},
	})
	if err != nil {
		return fmt.Errorf("failed to watch the schema file: %w", err)
	}
	s.definitions, err = readDefinitionsFile(path)
	return err
}

// readDefinitionsFile returns the content of a schema file that has the right form.
func readDefinitionsFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the operator names the file
	if err != nil {
		return nil, fmt.Errorf("failed to read the schema file: %w", err)
	}
	if err := schema.CheckForm(data); err != nil {
		return nil, fmt.Errorf("schema file %s: %w", path, err)
	}
	return data, nil
}

// addDefinitions sends own definitions to the leader until one answers. When the
// leader refuses them, this server goes on with the stored schema.
func (s *LDAPServer) addDefinitions(definitions []byte) {
	if len(definitions) == 0 {
		return
	}
	logger := s.logger.WithSource("system")
	for {
		err := s.backend.AddDefinitions(s.ctx, definitions)
		switch {
		case err == nil:
			logger.Info("schema file loaded", "file", s.config.Directory.SchemaFile)
			return
		case !errors.Is(err, replica.ErrUnavailable) && !errors.Is(err, replica.ErrUnknown):
			logger.Error("schema file refused, the stored schema stays", "file", s.config.Directory.SchemaFile, "error", err)
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(schemaRetryInterval):
		}
	}
}
