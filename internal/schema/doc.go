// Package schema holds the attribute types, object classes, syntaxes and matching
// rules of the directory (RFC 4512 and RFC 4517) and checks entries with them.
// docs/ldap-design.md is the binding design.
//
// # Definitions
//
// Default returns the standard schema, which comes from the RFCs. An operator can
// add own attribute types and object classes in a file of the form of RFC 4512,
// 4.2. Merge adds such a file to the stored definitions, and WithDefinitions
// builds the schema from the result:
//
//	stored, err = schema.Merge(stored, file, time.Now())
//	s, err := schema.WithDefinitions(stored)
//
// A schema never changes. The database engine owns the present one, so ask the
// engine for it at each operation.
//
// # Names
//
// An attribute has several names, an OID and options. Describe resolves each of
// them to one stored name.
//
// # Entries
//
// Classes checks the object classes of an entry and adds the missing superiors.
// Check then checks the attributes and their values:
//
//	classes, err := s.Classes([]string{"inetOrgPerson"})
//	err = classes.Check(attributes)
//
// An error wraps ErrObjectClass, ErrSyntax or ErrSingleValue and names the class
// or the attribute.
//
// # Values
//
// Equality, Ordering and Substrings return the comparison of an attribute. Values
// are equal when their comparison forms are equal. The filters and the indexes use
// the same forms.
package schema
