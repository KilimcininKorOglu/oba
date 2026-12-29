// Package main provides user management commands for the oba LDAP server.
package main

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// defaultDataDir is the default data directory for the database.
	defaultDataDir = "/var/lib/oba"

	// objectClassAttr is the attribute for object class.
	objectClassAttr = "objectclass"
)

// passwordReader is an interface for reading passwords.
// This allows for testing without actual terminal input.
type passwordReader interface {
	ReadPassword() (string, error)
}

// termPasswordReader reads passwords from the terminal.
type termPasswordReader struct {
	stdin io.Reader
}

func (t *termPasswordReader) ReadPassword() (string, error) {
	return readPasswordFromStdin(t.stdin)
}

// readPasswordFromStdin reads a password from stdin.
// For simplicity, this reads until newline. In production, you would
// disable echo using terminal-specific syscalls.
func readPasswordFromStdin(r io.Reader) (string, error) {
	password, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r"), nil
}

// userCmdImpl handles the user command with dependency injection for testing.
type userCmdImpl struct {
	stdout         io.Writer
	stderr         io.Writer
	stdin          io.Reader
	passwordReader passwordReader
	openDB         func(cfg *config.Config) (openedDB, error)
}

// openedDB is the database of a stopped server.
type openedDB struct {
	*engine.ObaDB
	close func() error
}

// openEngine opens the existing database of the configuration.
func openEngine(cfg *config.Config) (openedDB, error) {
	dir := cfg.Storage.DataDir
	db, err := engine.Open(dir, storageOptions(cfg).WithDataDir(dir).WithCreateIfNotExists(false))
	if err != nil {
		return openedDB{}, err
	}
	return openedDB{db, db.Close}, nil
}

// newUserCmdImpl creates a new userCmdImpl with default dependencies.
func newUserCmdImpl() *userCmdImpl {
	return &userCmdImpl{
		stdout:         os.Stdout,
		stderr:         os.Stderr,
		stdin:          os.Stdin,
		passwordReader: &termPasswordReader{stdin: os.Stdin},
		openDB:         openEngine,
	}
}

// userOption is an option of a user subcommand in its help message.
type userOption struct {
	name string
	text string
}

var (
	dnOption      = userOption{"-dn string", "User DN (required)"}
	dataDirOption = userOption{"-data-dir string", fmt.Sprintf("Data directory (default the one of -config, else %q)", defaultDataDir)}
	configOption  = userOption{"-config string", "Configuration file of the server, needed for an encrypted database"}
)

// userCommand is a user subcommand.
type userCommand struct {
	name    string
	summary string
	options []userOption

	// define adds the flags of this subcommand besides -data-dir and -config. It
	// is nil when there are none.
	define func(fs *flag.FlagSet)

	// run does the work and returns the message for a success.
	run func(cfg *config.Config) (string, error)
}

// userConfig returns the configuration of the server whose data the command uses.
func userConfig(file, dataDir string) (*config.Config, error) {
	cfg, err := effectiveConfig(file)
	if err != nil {
		return nil, err
	}
	cfg.Storage.DataDir = cmp.Or(dataDir, cfg.Storage.DataDir, defaultDataDir)
	return cfg, nil
}

// execute parses args, runs the subcommand and returns the exit code.
func (u *userCmdImpl) execute(cmd userCommand, args []string) int {
	fs := flag.NewFlagSet("user "+cmd.name, flag.ContinueOnError)
	fs.SetOutput(u.stderr)
	dataDir := fs.String("data-dir", "", "Data directory")
	configFile := fs.String("config", "", "Configuration file of the server")
	help := fs.Bool("h", false, "Show help message")
	helpLong := fs.Bool("help", false, "Show help message")
	if cmd.define != nil {
		cmd.define(fs)
	}
	if err := fs.Parse(args); err != nil {
		return 1
	}

	if *help || *helpLong {
		return u.print(cmd.usage())
	}

	cfg, err := userConfig(*configFile, *dataDir)
	if err != nil {
		return u.fail(err)
	}
	message, err := cmd.run(cfg)
	if err != nil {
		return u.fail(err)
	}
	return u.print(message)
}

// usage returns the help message.
func (cmd userCommand) usage() string {
	var b strings.Builder
	b.WriteString(cmd.summary + "\n\nUsage:\n  oba user " + cmd.name + " [options]\n\nOptions:")
	for _, option := range cmd.options {
		b.WriteString("\n  " + option.name + "\n        " + option.text)
	}
	return b.String()
}

// print writes a message to stdout and returns the exit code.
func (u *userCmdImpl) print(message string) int {
	if _, err := fmt.Fprintln(u.stdout, message); err != nil {
		return u.fail(err)
	}
	return 0
}

// fail writes err to stderr and returns the exit code 1, which also reports a
// failed write.
func (u *userCmdImpl) fail(err error) int {
	if _, writeErr := fmt.Fprintf(u.stderr, "Error: %v\n", err); writeErr != nil {
		return 1
	}
	return 1
}

// executeForDN runs a subcommand that works on the user of the -dn flag.
func (u *userCmdImpl) executeForDN(cmd userCommand, args []string, run func(cfg *config.Config, dn string) (string, error)) int {
	var dn string
	define := cmd.define
	cmd.define = func(fs *flag.FlagSet) {
		fs.StringVar(&dn, "dn", "", "User DN (required)")
		if define != nil {
			define(fs)
		}
	}
	cmd.options = append([]userOption{dnOption}, cmd.options...)
	cmd.options = append(cmd.options, dataDirOption, configOption)
	cmd.run = func(cfg *config.Config) (string, error) {
		if dn == "" {
			return "", errors.New("-dn is required")
		}
		return run(cfg, dn)
	}
	return u.execute(cmd, args)
}

// promptPassword prompts for a password and returns it.
func (u *userCmdImpl) promptPassword(prompt string) (string, error) {
	if _, err := fmt.Fprint(u.stdout, prompt); err != nil {
		return "", err
	}
	password, err := u.passwordReader.ReadPassword()
	if err != nil {
		return "", fmt.Errorf("reading password: %w", err)
	}
	return password, nil
}

// promptNewPassword prompts for a password twice and returns it.
func (u *userCmdImpl) promptNewPassword(prompt, confirmPrompt string) (string, error) {
	password, err := u.promptPassword(prompt)
	if err != nil {
		return "", err
	}
	confirm, err := u.promptPassword(confirmPrompt)
	if err != nil {
		return "", err
	}
	if password != confirm {
		return "", errors.New("passwords do not match")
	}
	return password, nil
}

// withDB opens the database, calls fn and closes the database. Closing writes
// data to disk, so its error is an error of the command.
func (u *userCmdImpl) withDB(cfg *config.Config, fn func(db *engine.ObaDB) error) error {
	db, err := u.openDB(cfg)
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	return errors.Join(fn(db.ObaDB), db.close())
}

// directory is the directory of a stopped server. Its changes go the same way as
// the changes of a running server.
type directory struct {
	*backend.ObaBackend
	store *replica.Store
}

// withDirectory opens the directory for a change and calls fn. It refuses the data
// of a cluster, because a change on one server would make the servers different.
func (u *userCmdImpl) withDirectory(cfg *config.Config, fn func(directory) error) error {
	return u.withDB(cfg, func(db *engine.ObaDB) (err error) {
		feed := backend.NewChangeFeed()
		store, err := replica.OpenSingle(db, feed, cfg.Storage.DataDir, logging.NewNop())
		if errors.Is(err, replica.ErrHasMembers) {
			return fmt.Errorf("%w: use LDAP or the REST API of a running server", err)
		}
		if err != nil {
			return fmt.Errorf("failed to open the replicated log: %w", err)
		}
		defer fsutil.CloseInto(&err, store)
		be := backend.NewBackend(store, feed, cfg)
		defer be.Close()
		return fn(directory{be, store})
	})
}

// updateUser calls change with the present entry of a user.
func (u *userCmdImpl) updateUser(cfg *config.Config, dn string, change func(d directory, entry *storage.Entry) error) error {
	return u.withDirectory(cfg, func(d directory) error {
		entry, err := d.GetEntry(dn)
		if err != nil {
			return fmt.Errorf("failed to get user: %w", err)
		}
		if entry == nil {
			return fmt.Errorf("user not found: %s", dn)
		}
		if err := change(d, entry); err != nil {
			return fmt.Errorf("failed to update user: %w", err)
		}
		return nil
	})
}

// userAddCmdImpl handles the user add subcommand.
func (u *userCmdImpl) userAddCmdImpl(args []string) int {
	var askPassword bool
	cmd := userCommand{
		name:    "add",
		summary: "Add a new user",
		options: []userOption{{"-password", "Prompt for password"}},
		define: func(fs *flag.FlagSet) {
			fs.BoolVar(&askPassword, "password", false, "Prompt for password")
		},
	}
	return u.executeForDN(cmd, args, func(cfg *config.Config, dn string) (string, error) {
		entry := backend.NewEntry(dn)
		if askPassword {
			password, err := u.promptNewPassword("Enter password: ", "Confirm password: ")
			if err != nil {
				return "", err
			}
			if password != "" {
				entry.SetAttribute(backend.PasswordAttribute, password)
			}
		}
		return "User added: " + dn, u.addUser(cfg, entry)
	})
}

// makePerson makes the entry a person. The class needs a name and a surname, so
// both get the value that names the entry until someone sets the real ones.
func (d directory) makePerson(entry *backend.Entry) error {
	name, err := d.ParseDN(entry.DN)
	if err != nil {
		return fmt.Errorf("invalid DN %q: %w", entry.DN, err)
	}
	if name.Depth() == 0 {
		return fmt.Errorf("invalid DN %q: it names no entry", entry.DN)
	}
	value := name.Name().Values[0].Value
	entry.SetAttribute(objectClassAttr, "inetOrgPerson")
	entry.SetAttribute("cn", value)
	entry.SetAttribute("sn", value)
	return nil
}

// addUser stores the entry of a new user.
func (u *userCmdImpl) addUser(cfg *config.Config, entry *backend.Entry) error {
	return u.withDirectory(cfg, func(d directory) error {
		if err := d.makePerson(entry); err != nil {
			return err
		}
		err := d.Add(entry)
		if errors.Is(err, backend.ErrEntryExists) {
			return fmt.Errorf("user already exists: %s", entry.DN)
		}
		if err != nil {
			return fmt.Errorf("failed to add user: %w", err)
		}
		return nil
	})
}

// userDeleteCmdImpl handles the user delete subcommand.
func (u *userCmdImpl) userDeleteCmdImpl(args []string) int {
	cmd := userCommand{name: "delete", summary: "Delete a user"}
	return u.executeForDN(cmd, args, func(cfg *config.Config, dn string) (string, error) {
		return "User deleted: " + dn, u.deleteUser(cfg, dn)
	})
}

// deleteUser removes the entry of a user.
func (u *userCmdImpl) deleteUser(cfg *config.Config, dn string) error {
	return u.withDirectory(cfg, func(d directory) error {
		err := d.Delete(dn)
		if errors.Is(err, backend.ErrEntryNotFound) {
			return fmt.Errorf("user not found: %s", dn)
		}
		if err != nil {
			return fmt.Errorf("failed to delete user: %w", err)
		}
		return nil
	})
}

// userListCmdImpl handles the user list subcommand.
func (u *userCmdImpl) userListCmdImpl(args []string) int {
	var base string
	return u.execute(userCommand{
		name:    "list",
		summary: "List users",
		options: []userOption{{"-base string", "Base DN for search"}, dataDirOption, configOption},
		define: func(fs *flag.FlagSet) {
			fs.StringVar(&base, "base", "", "Base DN for search")
		},
		run: func(cfg *config.Config) (string, error) {
			var count int
			err := u.withDB(cfg, func(db *engine.ObaDB) error {
				var err error
				count, err = u.listUsers(db, base)
				return err
			})
			return fmt.Sprintf("\nTotal: %d user(s)", count), err
		},
	}, args)
}

// listUsers prints the users under base and returns their number.
func (u *userCmdImpl) listUsers(db storage.Reader, base string) (int, error) {
	iter := db.SearchByDN(nil, base, storage.ScopeSubtree)
	defer iter.Close()

	count := 0
	for iter.Next() {
		entry := iter.Entry()
		if !isUserEntry(entry) {
			continue
		}
		status := ""
		if isAccountLocked(entry) {
			status = " [LOCKED]"
		}
		if _, err := fmt.Fprintf(u.stdout, "%s%s\n", entry.DN, status); err != nil {
			return count, err
		}
		count++
	}
	if err := iter.Error(); err != nil {
		return count, fmt.Errorf("search failed: %w", err)
	}
	return count, nil
}

// isUserEntry checks if an entry is a user entry.
func isUserEntry(entry *storage.Entry) bool {
	return slices.ContainsFunc(entry.GetAttribute(objectClassAttr), func(class []byte) bool {
		return slices.ContainsFunc([]string{"person", "inetOrgPerson", "organizationalPerson"}, func(user string) bool {
			return strings.EqualFold(string(class), user)
		})
	})
}

// isAccountLocked checks if an account is locked.
func isAccountLocked(entry *storage.Entry) bool {
	lockedTime := entry.GetAttribute(backend.AccountLockedAttribute)
	return len(lockedTime) > 0 && len(lockedTime[0]) > 0
}

// userPasswdCmdImpl handles the user passwd subcommand.
func (u *userCmdImpl) userPasswdCmdImpl(args []string) int {
	cmd := userCommand{name: "passwd", summary: "Change user password"}
	return u.executeForDN(cmd, args, func(cfg *config.Config, dn string) (string, error) {
		password, err := u.promptNewPassword("Enter new password: ", "Confirm new password: ")
		if err != nil {
			return "", err
		}
		if password == "" {
			return "", errors.New("the password is empty")
		}
		return "Password changed for: " + dn, u.updateUser(cfg, dn, func(d directory, _ *storage.Entry) error {
			return d.Modify(dn, []backend.Modification{*backend.NewModification(backend.ModReplace, backend.PasswordAttribute, password)})
		})
	})
}

// userLockCmdImpl handles the user lock subcommand.
func (u *userCmdImpl) userLockCmdImpl(args []string) int {
	cmd := userCommand{name: "lock", summary: "Lock a user account"}
	return u.executeForDN(cmd, args, func(cfg *config.Config, dn string) (string, error) {
		return "User locked: " + dn, u.updateUser(cfg, dn, func(d directory, entry *storage.Entry) error {
			if isAccountLocked(entry) {
				return fmt.Errorf("user is already locked: %s", dn)
			}
			lock := backend.NewModification(backend.ModReplace, backend.AccountLockedAttribute, backend.FormatTimestamp(time.Now()))
			return d.Modify(dn, []backend.Modification{*lock})
		})
	})
}

// userUnlockCmdImpl handles the user unlock subcommand.
func (u *userCmdImpl) userUnlockCmdImpl(args []string) int {
	cmd := userCommand{name: "unlock", summary: "Unlock a user account"}
	return u.executeForDN(cmd, args, func(cfg *config.Config, dn string) (string, error) {
		return "User unlocked: " + dn, u.updateUser(cfg, dn, func(d directory, entry *storage.Entry) error {
			failures, err := d.store.Login(entry.Key)
			if err != nil {
				return err
			}
			if !isAccountLocked(entry) && len(failures) == 0 {
				return fmt.Errorf("user is not locked: %s", dn)
			}
			return d.UnlockAccount(dn, "")
		})
	})
}
