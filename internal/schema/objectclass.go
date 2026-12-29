package schema

import "cmp"

// ObjectClassKind represents the type of an LDAP object class.
// LDAP defines three kinds of object classes: abstract, structural, and auxiliary.
type ObjectClassKind int

const (
	// ObjectClassAbstract represents an abstract object class.
	// Abstract classes cannot be instantiated directly and serve as
	// templates for other object classes.
	ObjectClassAbstract ObjectClassKind = iota

	// ObjectClassStructural represents a structural object class.
	// Every entry must have exactly one structural object class.
	// Structural classes define the core identity of an entry.
	ObjectClassStructural

	// ObjectClassAuxiliary represents an auxiliary object class.
	// Auxiliary classes provide additional attributes to entries
	// and can be combined with structural classes.
	ObjectClassAuxiliary
)

// String returns the string representation of the ObjectClassKind.
func (k ObjectClassKind) String() string {
	switch k {
	case ObjectClassAbstract:
		return "ABSTRACT"
	case ObjectClassStructural:
		return "STRUCTURAL"
	case ObjectClassAuxiliary:
		return "AUXILIARY"
	default:
		return "UNKNOWN"
	}
}

// ObjectClass represents an LDAP object class definition.
// Object classes define the set of attributes that entries of that class
// must have (MUST) and may have (MAY).
type ObjectClass struct {
	OID       string          // Object Identifier (e.g., "2.5.6.6")
	Name      string          // Primary name (e.g., "person")
	Names     []string        // All names including aliases
	Desc      string          // Human-readable description
	Obsolete  bool            // Whether this object class is obsolete
	Superiors []string        // Names or OIDs of the direct superclasses
	Kind      ObjectClassKind // Abstract, Structural, or Auxiliary
	Must      []string        // Required attribute names
	May       []string        // Optional attribute names
}

// CanonicalName returns the first name of the definition, or the OID of a class
// without a name.
func (oc *ObjectClass) CanonicalName() string { return cmp.Or(oc.Name, oc.OID) }

// NewObjectClass creates a new ObjectClass with the given OID and name.
// The default kind is ObjectClassStructural.
func NewObjectClass(oid, name string) *ObjectClass {
	return &ObjectClass{
		OID:   oid,
		Name:  name,
		Names: []string{name},
		Kind:  ObjectClassStructural,
		Must:  []string{},
		May:   []string{},
	}
}

// IsAbstract returns true if this is an abstract object class.
func (oc *ObjectClass) IsAbstract() bool {
	return oc.Kind == ObjectClassAbstract
}

// IsStructural returns true if this is a structural object class.
func (oc *ObjectClass) IsStructural() bool {
	return oc.Kind == ObjectClassStructural
}

// IsAuxiliary returns true if this is an auxiliary object class.
func (oc *ObjectClass) IsAuxiliary() bool {
	return oc.Kind == ObjectClassAuxiliary
}
