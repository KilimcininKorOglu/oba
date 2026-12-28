package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// An inline rule must mean the same as the rule in an ACL file. A deny rule that
// loses its deny would open what its author wanted to close.
func TestInlineRulesKeepDenyAndScope(t *testing.T) {
	const text = `acl:
  defaultPolicy: "deny"
  rules:
    - target: "` + bobDN + `"
      subject: "*"
      rights: ["all"]
      deny: True
    - target: "ou=users,dc=example,dc=com"
      subject: "authenticated"
      scope: "onelevel"
      rights: ["read", "search"]
`
	cfg := testutil.Must(config.ParseConfig([]byte(text)))(t)
	for _, err := range config.ValidateConfig(cfg) {
		if strings.Contains(err.Error(), "acl") {
			t.Errorf("validation refuses the rules: %v", err)
		}
	}
	// A config that the server saves must keep them too.
	cfg = testutil.Must(config.ParseConfig([]byte(cfg.YAML())))(t)
	srv := newDirectoryServer(t, cfg.ACL.Rules)
	entries, code := connectAs(t, srv, aliceDN, userSecret).search(searchOptions{})
	testutil.Equal(t, "search", code, ldap.ResultSuccess)
	if _, ok := entries[aliceDN]; !ok || len(entries) != 1 {
		t.Errorf("found %v, want only alice", entries)
	}
}

func TestUnknownDenyValueIsRefused(t *testing.T) {
	const rule = `rules:
  - target: "*"
    subject: "*"
    rights: ["read"]
    deny: ture
`
	path := filepath.Join(t.TempDir(), "acl.yaml")
	testutil.NoError(t, os.WriteFile(path, []byte("version: 1\n"+rule), 0o600))
	if _, err := acl.LoadFromFile(path); err == nil {
		t.Error("the ACL file loads with an unknown deny value")
	}
	inline := "acl:\n  " + strings.ReplaceAll(strings.TrimSpace(rule), "\n", "\n  ") + "\n"
	if _, err := config.ParseConfig([]byte(inline)); err == nil {
		t.Error("the config loads with an unknown deny value")
	}
}
