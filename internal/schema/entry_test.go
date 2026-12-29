package schema

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// checkEntry checks an entry given as "name: value" lines and returns its classes.
func checkEntry(s *Schema, lines ...string) (*EntryClasses, error) {
	attributes := make(map[string][]string)
	for _, line := range lines {
		name, value, _ := strings.Cut(line, ": ")
		attributes[strings.ToLower(name)] = append(attributes[strings.ToLower(name)], value)
	}
	classes, err := s.Classes(attributes["objectclass"])
	if err != nil {
		return nil, err
	}
	attributes["objectclass"] = classes.Values
	return classes, classes.Check(attributes)
}

func TestEntriesThatFitTheSchema(t *testing.T) {
	s := LoadDefaultSchema()
	for name, tt := range map[string]struct {
		lines      []string
		structural string
		classes    []string
	}{
		"superiors are added": {
			[]string{"objectClass: inetOrgPerson", "cn: Alice", "sn: Smith"},
			"inetOrgPerson", []string{"inetOrgPerson", "organizationalPerson", "person", "top"},
		},
		"auxiliary class": {
			[]string{"objectClass: organization", "objectClass: dcObject", "o: Example", "dc: example"},
			"organization", []string{"organization", "dcObject", "top"},
		},
		"option of a required attribute": {
			[]string{"objectClass: person", "cn;lang-tr: Ayşe", "sn: Çelik"}, "person", []string{"person", "top"},
		},
		"operational attribute that closes the account": {
			[]string{"objectClass: person", "cn: Alice", "sn: Smith", "obaDisabled: TRUE"}, "person", []string{"person", "top"},
		},
		"server attributes are not examined": {
			[]string{"objectClass: person", "cn: Alice", "sn: Smith", "createTimestamp: ?"}, "person", []string{"person", "top"},
		},
		"extensibleObject allows user attributes": {
			[]string{"objectClass: person", "objectClass: extensibleObject", "cn: Alice", "sn: Smith", "gidNumber: 5"},
			"person", []string{"person", "extensibleObject", "top"},
		},
	} {
		classes, err := checkEntry(s, tt.lines...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if classes.Structural.Name != tt.structural || !slices.Equal(slices.Sorted(slices.Values(classes.Values)), slices.Sorted(slices.Values(tt.classes))) {
			t.Errorf("%s: classes %v with the structural class %s, want %v with %s", name, classes.Values, classes.Structural.Name, tt.classes, tt.structural)
		}
	}
}

func TestEntriesThatBreakTheSchema(t *testing.T) {
	s := LoadDefaultSchema()
	person := []string{"objectClass: person", "cn: Alice", "sn: Smith"}
	for name, tt := range map[string]struct {
		lines []string
		want  error
		names string // The message names what is wrong.
	}{
		"no class":                      {[]string{"cn: Alice"}, ErrObjectClass, "structural"},
		"unknown class":                 {[]string{"objectClass: persona", "cn: Alice"}, ErrObjectClass, "persona"},
		"only an auxiliary class":       {[]string{"objectClass: dcObject", "dc: example"}, ErrObjectClass, "structural"},
		"only an abstract class":        {[]string{"objectClass: top"}, ErrObjectClass, "structural"},
		"two chains":                    {[]string{"objectClass: groupOfNames", "objectClass: posixGroup", "cn: g", "member: cn=a", "gidNumber: 1"}, ErrObjectClass, "groupOfNames"},
		"missing sn":                    {[]string{"objectClass: person", "cn: Alice"}, ErrObjectClass, "sn"},
		"subtype for a required type":   {[]string{"objectClass: person", "name: Alice", "sn: Smith"}, ErrObjectClass, "cn"},
		"attribute of another class":    {append(slices.Clone(person), "mail: a@example.com"), ErrObjectClass, "mail"},
		"operational without its class": {append(slices.Clone(person), "ref: ldap://example.com"), ErrObjectClass, "ref"},
		"extensible does not allow operational": {append(slices.Clone(person), "objectClass: extensibleObject", "ref: ldap://example.com"),
			ErrObjectClass, "ref"},
		"wrong telephone number": {append(slices.Clone(person), "telephoneNumber: abc"), ErrSyntax, "telephoneNumber"},
		"two values of a single-valued type": {[]string{"objectClass: inetOrgPerson", "cn: Alice", "sn: Smith", "displayName: A", "displayName: B"},
			ErrSingleValue, "displayName"},
	} {
		_, err := checkEntry(s, tt.lines...)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		} else if !strings.Contains(err.Error(), tt.names) {
			t.Errorf("%s: the message %q does not name %s", name, err, tt.names)
		}
	}
}
