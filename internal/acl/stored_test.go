package acl

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

const storedTestFile = `# The rules of the test.
version: 1
defaultPolicy: deny
rules:
  - target: "*"
    subject: "cn=reader,dc=example,dc=com"
    rights: [read]
`

// clusterStore is the store of a server that has other members.
type clusterStore struct{ *value.Memory }

func (clusterStore) SoleServer() uint64 { return 0 }

// startManager returns the manager of a server that starts with the file.
func startManager(t *testing.T, path string, store value.Store) *Manager {
	t.Helper()
	m := testutil.Must(NewManager(&ManagerConfig{FilePath: path}))(t)
	testutil.NoError(t, m.Attach(store))
	return m
}

func ruleFor(subject string) *ACL { return NewACL("dc=example,dc=com", subject, Read|Search) }

func subjects(m *Manager) string {
	var names []string
	for _, rule := range m.GetRules() {
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(rule.Subject, "cn="), ",dc=example,dc=com"))
	}
	return strings.Join(names, " ")
}

func editACLFile(t *testing.T, path, text string) {
	t.Helper()
	testutil.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// docs/cluster-design.md: after the first change through the API every start uses
// the stored rules. A single server takes an edit of its file as a change, also
// one from the time when it did not run.
func TestStoredRulesSurviveRestart(t *testing.T) {
	edited := strings.Replace(storedTestFile, "reader", "editor", 1)
	tests := map[string]struct {
		readOnly bool // The server cannot write its file.
		edit     string
		want     string
	}{
		"saved file":              {want: "reader self"},
		"file cannot be written":  {readOnly: true, want: "reader self"},
		"edit while stopped":      {edit: edited, want: "editor"},
		"edit of an old file":     {readOnly: true, edit: edited, want: "editor"},
		"back to the first rules": {edit: storedTestFile, want: "reader"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store, path := &value.Memory{}, createTempACLFile(t, storedTestFile)
			m := startManager(t, path, store)
			if tt.readOnly {
				// A directory in the place of the file cannot be read or replaced.
				testutil.NoError(t, os.Remove(path))
				testutil.NoError(t, os.Mkdir(path, 0o700))
			}
			err := m.Change(InsertRule(ruleFor("self"), -1))
			testutil.Equal(t, "not saved", errors.Is(err, ErrNotSaved), tt.readOnly)
			testutil.Equal(t, "active rules", subjects(m), "reader self")
			if tt.readOnly {
				testutil.NoError(t, os.Remove(path))
				editACLFile(t, path, storedTestFile)
			}

			if tt.edit != "" {
				editACLFile(t, path, tt.edit)
			}
			testutil.Equal(t, "rules after the restart", subjects(startManager(t, path, store)), tt.want)
			testutil.Equal(t, "rules after the next one", subjects(startManager(t, path, store)), tt.want)
		})
	}
}

// docs/cluster-design.md: the files of the servers can differ, so with several
// members they have no effect after the first change.
func TestFilesHaveNoEffectInCluster(t *testing.T) {
	store := clusterStore{&value.Memory{}}
	firstPath := createTempACLFile(t, storedTestFile)
	secondPath := createTempACLFile(t, strings.Replace(storedTestFile, "reader", "other", 1))
	first, second := startManager(t, firstPath, store), startManager(t, secondPath, store)
	testutil.Equal(t, "rules of the second file", subjects(second), "other")

	testutil.NoError(t, first.Change(InsertRule(ruleFor("self"), 0)))
	testutil.NoError(t, second.Refresh())
	testutil.Equal(t, "rules on the second server", subjects(second), "self reader")
	testutil.Equal(t, "file of the first server", string(testutil.Must(os.ReadFile(firstPath))(t)), storedTestFile)

	editACLFile(t, secondPath, strings.Replace(storedTestFile, "reader", "intruder", 1))
	for name, reload := range map[string]func() error{"reload": second.Reload, "edit": second.ReloadEdits} {
		if err := reload(); !errors.Is(err, ErrReplicatedRules) {
			t.Errorf("%s = %v, want %v", name, err, ErrReplicatedRules)
		}
		testutil.Equal(t, "rules after the "+name, subjects(second), "self reader")
	}
	testutil.Equal(t, "rules after a restart", subjects(startManager(t, secondPath, store)), "self reader")

	// The file of the last server is older than the rules of the cluster. It must
	// not win only because the other servers are gone.
	alone := startManager(t, secondPath, store.Memory)
	testutil.Equal(t, "rules of the last server", subjects(alone), "self reader")
	editACLFile(t, secondPath, strings.Replace(storedTestFile, "reader", "editor", 1))
	testutil.NoError(t, alone.ReloadEdits())
	testutil.Equal(t, "rules after an edit", subjects(alone), "editor")
}

// An administrator edits the file while another one uses the API.
func TestChangeKeepsUnseenEdit(t *testing.T) {
	path := createTempACLFile(t, storedTestFile)
	m := startManager(t, path, &value.Memory{})
	editACLFile(t, path, strings.Replace(storedTestFile, "reader", "editor", 1))
	testutil.NoError(t, m.Change(InsertRule(ruleFor("self"), -1)))
	testutil.NoError(t, m.ReloadEdits())
	testutil.Equal(t, "active rules", subjects(m), "editor self")
	saved := testutil.Must(LoadFromFile(path))(t)
	testutil.Equal(t, "rules in the file", len(saved.Rules), 2)
}

func TestReloadTakesBackUnsavedChange(t *testing.T) {
	path := createTempACLFile(t, storedTestFile)
	m := startManager(t, path, &value.Memory{})
	testutil.NoError(t, m.Change(RemoveRule(0)))
	editACLFile(t, path, storedTestFile)
	testutil.NoError(t, m.Reload())
	testutil.Equal(t, "active rules", subjects(m), "reader")

	// The file cannot hold this rule, so it has no edit, but the reload still counts.
	if err := m.Change(InsertRule(NewACL("dc=example,dc=com'", "*", Read), 0)); !errors.Is(err, ErrNotSaved) {
		t.Fatalf("error = %v, want %v", err, ErrNotSaved)
	}
	testutil.NoError(t, m.Reload())
	testutil.Equal(t, "rules after the second reload", subjects(m), "reader")
}

// Two servers change the rules at the same time. The second change must start
// from the first one, also when its server has not seen it yet.
func TestChangeStartsFromStoredRules(t *testing.T) {
	store := clusterStore{&value.Memory{}}
	path := createTempACLFile(t, storedTestFile)
	first, second := startManager(t, path, store), startManager(t, path, store)
	testutil.NoError(t, first.Change(InsertRule(ruleFor("self"), -1)))
	testutil.NoError(t, second.Change(ReplacePolicy("ALLOW")))
	testutil.Equal(t, "rules", subjects(second), "reader self")
	testutil.Equal(t, "policy", second.GetConfig().DefaultPolicy, "allow")
}

func TestRefusedChangeChangesNothing(t *testing.T) {
	incomplete := ruleFor("self")
	incomplete.Rights = 0
	for name, change := range map[string]Change{
		"no rule":         InsertRule(nil, 0),
		"incomplete rule": InsertRule(incomplete, 0),
		"wrong subject":   InsertRule(ruleFor("everyone"), 0),
		"wrong target":    ReplaceRule(0, NewACL("ou=users,,dc=com", "*", Read)),
		"other rules in a name": InsertRule(NewACL(
			"*\"\n  - target: \"*\"\n    subject: \"*\"\n    rights: [all]\n    x: \"", "*", Read), 0),
		"replaces nothing": ReplaceRule(1, ruleFor("self")),
		"replace with nil": ReplaceRule(0, nil),
		"removes nothing":  RemoveRule(-1),
		"unknown policy":   ReplacePolicy("maybe"),
		"unknown action":   {Action: "fly"},
	} {
		t.Run(name, func(t *testing.T) {
			store, path := &value.Memory{}, createTempACLFile(t, storedTestFile)
			m := startManager(t, path, store)
			if err := m.Change(change); !errors.Is(err, ErrInvalidChange) {
				t.Errorf("error = %v, want %v", err, ErrInvalidChange)
			}
			testutil.Equal(t, "rules", subjects(m), "reader")
			testutil.Equal(t, "stored size", len(testutil.Must(store.Value())(t)), 0)
			testutil.Equal(t, "file", string(testutil.Must(os.ReadFile(path))(t)), storedTestFile)
		})
	}
}

// A deny rule that loses a part on its way to the file or to another server opens
// what its author closed.
func TestRuleKeepsItsMeaning(t *testing.T) {
	rule := NewACL(`cn=Smith\, John,dc=example,dc=com`, "*", Read|Compare).WithScope(ScopeOne).
		WithAttributes("mail", "cn").WithDeny(true)
	sent := testutil.Must(json.Marshal(InsertRule(rule, 0)))(t)
	var received Change
	testutil.NoError(t, json.Unmarshal(sent, &received))

	path := createTempACLFile(t, storedTestFile)
	m := startManager(t, path, &value.Memory{})
	testutil.NoError(t, m.Change(received))
	for name, config := range map[string]*Config{"server": m.GetConfig(), "file": testutil.Must(LoadFromFile(path))(t)} {
		testutil.Equal(t, "rule of the "+name, fmt.Sprintf("%+v", *config.Rules[0]), fmt.Sprintf("%+v", *rule))
	}
	if text := string(testutil.Must(os.ReadFile(path))(t)); !strings.HasPrefix(text, "# The rules of the test.\n") {
		t.Errorf("the file lost its comment:\n%s", text)
	}

	received = Change{}
	if err := json.Unmarshal([]byte(`{"action":"insert","rule":{"target":"*","subject":"*","rights":["fly"]}}`), &received); err == nil {
		t.Error("a rule with an unknown right is accepted")
	}
	testutil.NoError(t, json.Unmarshal([]byte(`{"action":"insert","rule":{"target":"*","subject":"*","rights":["read"]}}`), &received))
	testutil.Equal(t, "scope of a rule without one", received.Rule.Scope, ScopeSubtree)
}

// A value that would give other rules must not reach the file.
func TestHostileRuleStaysOutOfTheFile(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	for _, target := range []string{
		"cn=x\n  - target: '*'\n    subject: '*'\n    rights: [all]\n    x: y",
		"cn=${OBA_TEST_SECRET}",
		"dc=example,dc=com'",
	} {
		path := createTempACLFile(t, storedTestFile)
		m := startManager(t, path, &value.Memory{})
		if err := m.Change(InsertRule(NewACL(target, "*", Read), 0)); !errors.Is(err, ErrNotSaved) {
			t.Errorf("%q: error = %v, want %v", target, err, ErrNotSaved)
		}
		testutil.Equal(t, "file", string(testutil.Must(os.ReadFile(path))(t)), storedTestFile)
		testutil.NoError(t, m.ReloadEdits())
		testutil.Equal(t, "rules", subjects(m), "* reader")
	}
}

// Without its rules a server must not start with those of an old file.
func TestDamagedStoreStopsTheStart(t *testing.T) {
	for _, data := range []string{"{", `{"rules":null}`, `{"rules":{"defaultPolicy":"maybe"}}`} {
		store := &value.Memory{}
		testutil.NoError(t, store.Replace(func([]byte) ([]byte, error) { return []byte(data), nil }))
		m := testutil.Must(NewManager(nil))(t)
		if err := m.Attach(store); err == nil {
			t.Errorf("Attach() with %s = nil, want an error", data)
		}
	}
}
