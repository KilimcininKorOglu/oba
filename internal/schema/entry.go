package schema

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The errors of an entry that does not fit the schema.
var (
	ErrObjectClass = errors.New("schema: object class violation")
	ErrSyntax      = errors.New("schema: the value has a wrong syntax")
	ErrSingleValue = errors.New("schema: the attribute can have only one value")
)

const (
	topClass        = "top"
	extensibleClass = "extensibleObject"

	// AliasClass is the class of an entry that is another name for an entry
	// (RFC 4512, 2.6).
	AliasClass = "alias"

	// ReferralClass is the class of an entry whose subtree another server holds
	// (RFC 3296, 2.1).
	ReferralClass = "referral"
)

// IsAlias tells if a stored entry is an alias.
func (s *Schema) IsAlias(attributes map[string][][]byte) bool {
	return s.hasClass(attributes, AliasClass)
}

// IsReferral tells if a stored entry is a referral.
func (s *Schema) IsReferral(attributes map[string][][]byte) bool {
	return s.hasClass(attributes, ReferralClass)
}

// hasClass looks only at the values, because a stored entry names all its classes.
func (s *Schema) hasClass(attributes map[string][][]byte, name string) bool {
	class := s.GetObjectClass(name)
	return slices.ContainsFunc(attributes["objectclass"], func(value []byte) bool {
		return s.GetObjectClass(string(value)) == class
	})
}

// EntryClasses are the object classes of an entry with all their superiors.
type EntryClasses struct {
	// Values are the names that the entry gets: the given ones and then those of
	// the superiors that were missing.
	Values []string

	// Structural is the structural object class of the entry (RFC 4512, 2.4.2).
	Structural *ObjectClass

	schema *Schema
	all    []*ObjectClass
}

// ClassAttributes returns the attributes that a class and its superiors require or
// allow, or nil for an unknown class. An attribute can come more than once.
func (s *Schema) ClassAttributes(nameOrOID string) []*AttributeType {
	classes := &EntryClasses{schema: s}
	classes.addWithSuperiors(s.GetObjectClass(nameOrOID))
	var attributes []*AttributeType
	for _, class := range classes.all {
		for _, name := range slices.Concat(class.Must, class.May) {
			if at := s.GetAttributeType(name); at != nil {
				attributes = append(attributes, at)
			}
		}
	}
	return attributes
}

// Classes reads the objectClass values of an entry.
func (s *Schema) Classes(values []string) (*EntryClasses, error) {
	classes := &EntryClasses{schema: s, Values: slices.Clone(values)}
	var given []*ObjectClass
	for _, value := range values {
		class := s.GetObjectClass(value)
		if class == nil {
			return nil, fmt.Errorf("%w: the object class %q is unknown", ErrObjectClass, value)
		}
		given = append(given, class)
	}
	for _, class := range given {
		if !class.IsAbstract() {
			classes.addWithSuperiors(class)
		}
	}
	if err := classes.findStructural(); err != nil {
		return nil, err
	}
	// RFC 4512, 2.4.1: all entries belong to top.
	classes.addWithSuperiors(s.GetObjectClass(topClass))

	for _, class := range given {
		if !slices.Contains(classes.all, class) {
			return nil, fmt.Errorf("%w: no class of the entry inherits from the abstract class %s", ErrObjectClass, class.CanonicalName())
		}
	}
	for _, class := range classes.all {
		if !slices.Contains(given, class) {
			classes.Values = append(classes.Values, class.CanonicalName())
		}
	}
	return classes, nil
}

func (c *EntryClasses) addWithSuperiors(class *ObjectClass) {
	if class == nil || slices.Contains(c.all, class) {
		return
	}
	c.all = append(c.all, class)
	for _, superior := range class.Superiors {
		c.addWithSuperiors(c.schema.GetObjectClass(superior))
	}
}

// findStructural finds the structural class that is no superior of another one.
// More of them would be more than one chain.
func (c *EntryClasses) findStructural() error {
	for _, class := range c.all {
		if !class.IsStructural() || c.hasStructuralBelow(class) {
			continue
		}
		if c.Structural != nil {
			return fmt.Errorf("%w: an entry cannot be both %s and %s", ErrObjectClass, c.Structural.CanonicalName(), class.CanonicalName())
		}
		c.Structural = class
	}
	if c.Structural == nil {
		return fmt.Errorf("%w: the entry has no structural object class", ErrObjectClass)
	}
	return nil
}

func (c *EntryClasses) hasStructuralBelow(class *ObjectClass) bool {
	return slices.ContainsFunc(c.all, func(other *ObjectClass) bool {
		return other != class && other.IsStructural() && c.schema.inherits(other, class)
	})
}

// inherits tells if the class is the other one or has it as a superior.
func (s *Schema) inherits(class, superior *ObjectClass) bool {
	return class == superior || slices.ContainsFunc(class.Superiors, func(name string) bool {
		direct := s.GetObjectClass(name)
		return direct != nil && s.inherits(direct, superior)
	})
}

// Has tells if the entry belongs to one of the classes, also as a superior. The
// names are those of standard classes.
func (c *EntryClasses) Has(names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		return slices.Contains(c.all, c.schema.GetObjectClass(name))
	})
}

// Check checks the attributes of an entry with these classes. The names are those
// of Description.Key. The attributes that only the server sets are not checked.
func (c *EntryClasses) Check(attributes map[string][]string) error {
	names := slices.Sorted(maps.Keys(attributes))
	present := make(map[*AttributeType]bool)
	for _, name := range names {
		present[c.typeOf(name)] = len(attributes[name]) > 0
	}
	if err := c.checkRequired(present); err != nil {
		return err
	}
	for _, name := range names {
		at := c.typeOf(name)
		if at != nil && at.NoUserMod {
			continue
		}
		if at == nil || !c.allows(at) {
			return fmt.Errorf("%w: no object class of the entry allows %s", ErrObjectClass, c.nameOf(name))
		}
		if err := c.checkValues(at, name, attributes[name]); err != nil {
			return err
		}
	}
	return nil
}

func (c *EntryClasses) typeOf(name string) *AttributeType {
	base, _, _ := strings.Cut(name, ";")
	return c.schema.GetAttributeType(base)
}

// nameOf returns the spelling of the definition for an error message.
func (c *EntryClasses) nameOf(name string) string {
	if description, known := c.schema.Describe(name); known {
		return description.String()
	}
	return name
}

func (c *EntryClasses) checkRequired(present map[*AttributeType]bool) error {
	for _, class := range c.all {
		for _, name := range class.Must {
			if !present[c.schema.GetAttributeType(name)] {
				return fmt.Errorf("%w: %s requires %s", ErrObjectClass, class.CanonicalName(), name)
			}
		}
	}
	return nil
}

// isAccountState tells if the attribute closes an account. An administrator can
// set it on every entry, so no object class has to allow it.
func isAccountState(at *AttributeType) bool {
	return at.Name == "obaDisabled" || at.Name == "pwdAccountLockedTime"
}

func (c *EntryClasses) allows(at *AttributeType) bool {
	if isAccountState(at) {
		return true
	}
	return slices.ContainsFunc(c.all, func(class *ObjectClass) bool {
		if class.Name == extensibleClass && !at.IsOperational() {
			return true
		}
		return slices.ContainsFunc(slices.Concat(class.Must, class.May), func(name string) bool {
			return c.schema.GetAttributeType(name) == at
		})
	})
}

func (c *EntryClasses) checkValues(at *AttributeType, name string, values []string) error {
	if at.SingleValue && len(values) > 1 {
		return fmt.Errorf("%w: %s", ErrSingleValue, c.nameOf(name))
	}
	for _, value := range values {
		if !c.schema.HasSyntax(at, []byte(value)) {
			return fmt.Errorf("%w: %s", ErrSyntax, c.nameOf(name))
		}
	}
	return nil
}
