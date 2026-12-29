package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"testing"
)

// publishedSchema returns a schema with own definitions and its published texts.
func publishedSchema(t *testing.T) (*Schema, map[string][]string) {
	t.Helper()
	s := mustBuild(t, mustMerge(t, "", employeeDefinitions))
	return s, s.Definitions()
}

// RFC 4512, 4.2 gives the attributes and RFC 4517 their syntaxes.
func TestPublishedDefinitionsHaveTheirSyntax(t *testing.T) {
	s, published := publishedSchema(t)
	want := []string{"attributeTypes", "ldapSyntaxes", "matchingRuleUse", "matchingRules", "objectClasses"}
	if got := slices.Sorted(maps.Keys(published)); !slices.Equal(got, want) {
		t.Fatalf("attributes = %q, want %q", got, want)
	}
	for attribute, texts := range published {
		at := s.GetAttributeType(attribute)
		for _, text := range texts {
			if !s.HasSyntax(at, []byte(text)) {
				t.Errorf("%s has the wrong value %s", attribute, text)
			}
		}
	}
	for attribute, name := range map[string]string{"attributeTypes": "'sicilNo'", "objectClasses": "'companyEmployee'"} {
		if !slices.ContainsFunc(published[attribute], func(text string) bool { return strings.Contains(text, name) }) {
			t.Errorf("%s does not have the own definition %s", attribute, name)
		}
	}
}

// publishedNames returns the OIDs and names of the published definitions.
func publishedNames(t *testing.T, published map[string][]string) map[string]bool {
	t.Helper()
	names := make(map[string]bool)
	for _, texts := range published {
		for _, text := range texts {
			tokens, err := tokenize(strings.TrimSpace(text[1 : len(text)-1]))
			if err != nil {
				t.Fatalf("%s: %v", text, err)
			}
			names[tokens[0]] = true
			if i := slices.Index(tokens, "NAME"); i > 0 {
				for _, name := range parseNames(tokens[i+1]) {
					names[strings.ToLower(name)] = true
				}
			}
		}
	}
	return names
}

// A client builds the schema from the entry alone, so each element that a
// definition names must be there.
func TestPublishedSchemaIsComplete(t *testing.T) {
	_, published := publishedSchema(t)
	names := publishedNames(t, published)
	check := func(text string, references ...string) {
		for _, reference := range references {
			if reference != "" && !names[strings.ToLower(reference)] {
				t.Errorf("%s names %s, which is not published", text, reference)
			}
		}
	}
	for _, text := range published["attributeTypes"] {
		at, err := parseAttributeType(text)
		if err != nil {
			t.Fatal(err)
		}
		check(text, at.Superior, at.Equality, at.Ordering, at.Substring, at.Syntax)
	}
	for _, text := range published["objectClasses"] {
		class, err := parseObjectClass(text)
		if err != nil {
			t.Fatal(err)
		}
		check(text, slices.Concat(class.Superiors, class.Must, class.May)...)
	}
	for _, text := range published["matchingRules"] {
		rule, err := parseMatchingRule(text)
		if err != nil {
			t.Fatal(err)
		}
		check(text, rule.Syntax)
	}
}

// RFC 4512, 4.1.4: a rule use names the types that an extensible filter can use
// the rule with. The types come from RFC 4519 and RFC 2307.
func TestPublishedRuleUses(t *testing.T) {
	_, published := publishedSchema(t)
	uses := make(map[string][]string)
	for _, text := range published["matchingRuleUse"] {
		tokens, err := tokenize(strings.TrimSpace(text[1 : len(text)-1]))
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		_, types, _ := strings.Cut(text, "APPLIES")
		uses[tokens[0]] = strings.Fields(strings.NewReplacer("(", "", ")", "", "$", "").Replace(types))
	}
	for oid, want := range map[string]struct{ has, lacks []string }{
		"2.5.13.5":  {[]string{"cn", "sn", "description", "sicilNo"}, []string{"uidNumber", "manager", "jpegPhoto"}},
		"2.5.13.14": {[]string{"uidNumber", "gidNumber"}, []string{"cn"}},
		"2.5.13.1":  {[]string{"manager", "member"}, []string{"cn", "uniqueMember"}},
	} {
		for _, name := range want.has {
			if !slices.Contains(uses[oid], name) {
				t.Errorf("rule %s does not apply to %s", oid, name)
			}
		}
		for _, name := range want.lacks {
			if slices.Contains(uses[oid], name) {
				t.Errorf("rule %s applies to %s", oid, name)
			}
		}
	}
	if _, found := uses["2.5.13.32"]; found {
		t.Error("wordMatch has a use, but the server does not have the rule")
	}
}

func TestPublishedDefinitionsDoNotChangeTheStandardOnes(t *testing.T) {
	before := len(Default().Definitions()["attributeTypes"])
	_, published := publishedSchema(t)
	if got := len(published["attributeTypes"]); got != before+1 {
		t.Errorf("own schema has %d types, want %d", got, before+1)
	}
	if after := len(Default().Definitions()["attributeTypes"]); after != before {
		t.Errorf("the standard schema has %d types, want %d", after, before)
	}
}

// RFC 4512, 4.2: a client keeps the schema until modifyTimestamp changes. So each
// change gives a later time, also two in one second or with a wrong clock.
func TestEachChangeGetsALaterTime(t *testing.T) {
	first := mustMerge(t, "", employeeDefinitions)
	if got := mustBuild(t, first).Modified(); got != "20300301100000Z" {
		t.Errorf("time of the first change = %s, want 20300301100000Z", got)
	}
	second := mustMerge(t, first, ownType("NAME 'costCenter' "+directoryStringType))
	if got := mustBuild(t, second).Modified(); got != "20300301100001Z" {
		t.Errorf("time of the second change = %s, want 20300301100001Z", got)
	}
	if again := mustMerge(t, second, employeeDefinitions); again != second {
		t.Errorf("no change gave %q, want %q", again, second)
	}
	early, err := Merge(nil, []byte(employeeDefinitions), changeTime.AddDate(-20, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustBuild(t, string(early)).Modified(); got <= Default().Modified() {
		t.Errorf("time with a slow clock = %s, want one after %s", got, Default().Modified())
	}
}

// Clients see a changed built-in definition only with a new standardModified. When
// this fails, set standardModified to the present time and the sum to the new one.
func TestStandardTimeBelongsToTheDefinitions(t *testing.T) {
	const wantTime, wantSum = "20261229103000Z", "b5faf25f1feeedc8"
	published := Default().Definitions()
	hash := sha256.New()
	for _, attribute := range slices.Sorted(maps.Keys(published)) {
		hash.Write([]byte(attribute + "\n" + strings.Join(published[attribute], "\n") + "\n"))
	}
	if sum := hex.EncodeToString(hash.Sum(nil))[:16]; sum != wantSum || standardModified != wantTime {
		t.Errorf("sum = %s and time = %s, want %s and %s", sum, standardModified, wantSum, wantTime)
	}
}
