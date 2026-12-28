package schema

import "testing"

// RFC 4512, 1.4: short names are case insensitive.
func TestNamesAreFoundInAnyCase(t *testing.T) {
	s := LoadDefaultSchema()
	for _, name := range []string{"cn", "CN", "commonName", "COMMONNAME", "2.5.4.3"} {
		if at := s.GetAttributeType(name); at == nil || at.OID != "2.5.4.3" {
			t.Errorf("attribute type %q = %v, want cn", name, at)
		}
	}
	if oc := s.GetObjectClass("INETORGPERSON"); oc == nil || oc.Name != "inetOrgPerson" {
		t.Errorf("object class = %v, want inetOrgPerson", oc)
	}
	if mr := s.GetMatchingRule("CASEIGNOREMATCH"); mr == nil || mr.Name != "caseIgnoreMatch" {
		t.Errorf("matching rule = %v, want caseIgnoreMatch", mr)
	}
	if rule := s.GetEffectiveEqualityMatch("MEMBER"); rule != "distinguishedNameMatch" {
		t.Errorf("equality rule of member = %q, want distinguishedNameMatch", rule)
	}
}
