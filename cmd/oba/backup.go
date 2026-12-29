package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/KilimcininKorOglu/oba/internal/backup"
	"github.com/KilimcininKorOglu/oba/internal/config"
)

// generateBackupFilename adds the time to the name of a backup file, unless the name
// already has a date.
func generateBackupFilename(output string) string {
	output = cmp.Or(output, "oba-backup.bak")
	digits := 0
	for _, c := range filepath.Base(output) {
		if !unicode.IsDigit(c) {
			digits = 0
			continue
		}
		if digits++; digits == len("20060102") {
			return output
		}
	}
	ext := filepath.Ext(output)
	name := strings.TrimSuffix(output, ext)
	if ext == "" {
		ext = ".bak"
	}
	return name + "-" + time.Now().Format("20060102-150405") + ext
}

// dataFlags are the flags of the backup and the restore command that tell where the
// data is and what form it has.
type dataFlags struct {
	*flag.FlagSet
	dataDir    string
	configFile string
	format     string
	help       bool
}

func newDataFlags(name string) *dataFlags {
	f := &dataFlags{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError)}
	f.SetOutput(os.Stderr)
	f.StringVar(&f.dataDir, "data-dir", "", "Data directory path")
	f.StringVar(&f.configFile, "config", "", "Configuration file of the server")
	f.StringVar(&f.format, "format", string(backup.FormatNative), "Backup format: native, ldif")
	f.BoolVar(&f.help, "h", false, "Show help message")
	f.BoolVar(&f.help, "help", false, "Show help message")
	return f
}

// load returns the configuration of the server. Its data directory is the one of the
// flags, if they name one.
func (f *dataFlags) load() (*config.Config, error) {
	if f.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	if format := backup.BackupFormat(f.format); format != backup.FormatNative && format != backup.FormatLDIF {
		return nil, fmt.Errorf("%w: %s", backup.ErrUnsupportedFormat, f.format)
	}
	if f.dataDir == "" && f.configFile == "" {
		return nil, errors.New("-data-dir or -config is required")
	}
	cfg, err := effectiveConfig(f.configFile)
	if err != nil {
		return nil, err
	}
	if f.dataDir != "" {
		cfg.Storage.DataDir = f.dataDir
	}
	return cfg, nil
}

func (f *dataFlags) isLDIF() bool { return backup.BackupFormat(f.format) == backup.FormatLDIF }

// reject returns an error for the first of the flags that the user gave.
func (f *dataFlags) reject(names ...string) (err error) {
	f.Visit(func(given *flag.Flag) {
		for _, name := range names {
			if given.Name == name && err == nil {
				err = fmt.Errorf("-%s has no meaning for the format %s", name, f.format)
			}
		}
	})
	return err
}

// runDataCommand reads the flags, does the work and returns the exit code.
func runDataCommand(f *dataFlags, args []string, usage func(io.Writer) error, work func(out io.Writer) error) int {
	if err := f.Parse(args); err != nil {
		return 1
	}
	if f.help {
		return showHelp(usage)
	}
	if err := work(os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

// backupCommand is the backup command with its flags.
type backupCommand struct {
	*dataFlags
	output         string
	baseDN         string
	compress       bool
	incremental    bool
	userAttributes bool
	noTimestamp    bool
}

func backupCmd(args []string) int {
	c := &backupCommand{dataFlags: newDataFlags("backup")}
	c.StringVar(&c.output, "output", "", "Output file path (timestamp added automatically)")
	c.StringVar(&c.baseDN, "base-dn", "", "Base DN for LDIF export (optional)")
	c.BoolVar(&c.compress, "compress", false, "Compress backup file")
	c.BoolVar(&c.incremental, "incremental", false, "Create incremental backup")
	c.BoolVar(&c.userAttributes, "user-attributes", false, "LDIF without the attributes of the server")
	c.BoolVar(&c.noTimestamp, "no-timestamp", false, "Don't add timestamp to filename")
	return runDataCommand(c.dataFlags, args, printBackupUsage, c.run)
}

func (c *backupCommand) run(out io.Writer) error {
	if c.output == "" {
		return errors.New("-output is required")
	}
	cfg, err := c.load()
	if err != nil {
		return err
	}
	if !c.noTimestamp {
		c.output = generateBackupFilename(c.output)
	}
	create := c.createNative
	if c.isLDIF() {
		create = c.createLDIF
	}
	stats, content, err := create(cfg)
	if err != nil {
		return err
	}
	return c.report(out, stats, content)
}

func (c *backupCommand) createNative(cfg *config.Config) (*backup.BackupStats, string, error) {
	if err := c.reject("base-dn", "user-attributes"); err != nil {
		return nil, "", err
	}
	stats, err := backup.NewBackupManager(nil).Backup(&backup.BackupOptions{
		OutputPath:  c.output,
		DataDir:     cfg.Storage.DataDir,
		Compress:    c.compress,
		Incremental: c.incremental,
		Format:      backup.FormatNative,
	})
	if err != nil {
		return nil, "", err
	}
	return stats, fmt.Sprintf("Files:       %d", stats.TotalPages), nil
}

func (c *backupCommand) createLDIF(cfg *config.Config) (*backup.BackupStats, string, error) {
	if err := c.reject("incremental"); err != nil {
		return nil, "", err
	}
	stats, err := exportLDIF(cfg, c.output, exportOptions{base: c.baseDN, userAttributes: c.userAttributes, compress: c.compress})
	if err != nil {
		return nil, "", err
	}
	return stats, fmt.Sprintf("Entries:     %d", stats.EntryCount), nil
}

func (c *backupCommand) report(out io.Writer, stats *backup.BackupStats, content string) error {
	compressed := ""
	if c.compress && stats.CompressedBytes > 0 {
		compressed = fmt.Sprintf("  Compressed:  %d\n", stats.CompressedBytes)
	}
	_, err := fmt.Fprintf(out, "Backup created: %s\n  %s\n  Total bytes: %d\n%s  Duration:    %v\n",
		c.output, content, stats.TotalBytes, compressed, stats.Duration.Round(time.Millisecond))
	return err
}

// restoreCommand is the restore command with its flags.
type restoreCommand struct {
	*dataFlags
	input    string
	verify   bool
	fileURLs bool
}

func restoreCmd(args []string) int {
	c := &restoreCommand{dataFlags: newDataFlags("restore")}
	c.StringVar(&c.input, "input", "", "Input backup file path")
	c.BoolVar(&c.verify, "verify", false, "Verify checksums before restore")
	c.BoolVar(&c.fileURLs, "file-urls", false, "Read the files that values of the LDIF file name")
	return runDataCommand(c.dataFlags, args, printRestoreUsage, c.run)
}

func (c *restoreCommand) run(out io.Writer) error {
	if c.input == "" {
		return errors.New("-input is required")
	}
	cfg, err := c.load()
	if err != nil {
		return err
	}
	startTime := time.Now()
	restore := c.restoreNative
	if c.isLDIF() {
		restore = c.restoreLDIF
	}
	content, err := restore(cfg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Restored: %s\n%s  Duration: %v\n", cfg.Storage.DataDir, content, time.Since(startTime).Round(time.Millisecond))
	return err
}

func (c *restoreCommand) restoreNative(cfg *config.Config) (string, error) {
	if err := c.reject("file-urls"); err != nil {
		return "", err
	}
	stats, err := backup.NewRestoreManager(cfg.Storage.DataDir).Restore(&backup.RestoreOptions{
		InputPath: c.input, Verify: c.verify, Format: backup.FormatNative, DataDir: cfg.Storage.DataDir,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("  Backup type: %s\n  Total pages: %d\n  Total bytes: %d\n", stats.BackupType, stats.TotalPages, stats.TotalBytes), nil
}

func (c *restoreCommand) restoreLDIF(cfg *config.Config) (string, error) {
	if err := c.reject("verify"); err != nil {
		return "", err
	}
	options := backup.LDIFOptions{}
	if c.fileURLs {
		options.ReadURL = backup.ReadFileURL
	}
	entries, err := importLDIF(cfg, c.input, options)
	if err != nil {
		return "", fmt.Errorf("%w: %w", backup.ErrRestoreFailed, err)
	}
	return fmt.Sprintf("  Entries: %d\n", entries), nil
}
