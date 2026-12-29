package schema

import (
	"errors"
	"fmt"
	"slices"
)

// ErrDefinition is returned for a definition that does not fit the schema.
var ErrDefinition = errors.New("schema: wrong definition")

// add adds the definitions, which can name each other in any order, and checks
// everything that they name.
func (s *Schema) add(types []*AttributeType, classes []*ObjectClass) error {
	for _, at := range types {
		s.AddAttributeType(at)
	}
	for _, class := range classes {
		s.AddObjectClass(class)
	}
	for _, at := range types {
		if err := s.completeType(at, nil); err != nil {
			return err
		}
		if err := s.checkType(at); err != nil {
			return err
		}
	}
	for _, class := range classes {
		if err := s.checkClass(class); err != nil {
			return err
		}
	}
	return nil
}

// completeType gives the type what it inherits from its superior (RFC 4512,
// 4.1.2). Other schemas share a complete type, so it is not written again.
func (s *Schema) completeType(at *AttributeType, below []*AttributeType) error {
	if slices.Contains(below, at) {
		return fmt.Errorf("%w: %s is its own superior", ErrDefinition, at.CanonicalName())
	}
	if at.Superior == "" {
		return nil
	}
	superior := s.GetAttributeType(at.Superior)
	if superior == nil {
		return fmt.Errorf("%w: %s names the unknown superior %s", ErrDefinition, at.CanonicalName(), at.Superior)
	}
	if err := s.completeType(superior, append(below, at)); err != nil {
		return err
	}
	inherit(&at.Syntax, superior.Syntax)
	inherit(&at.Equality, superior.Equality)
	inherit(&at.Ordering, superior.Ordering)
	inherit(&at.Substring, superior.Substring)
	return nil
}

func inherit(field *string, superior string) {
	if *field == "" && superior != "" {
		*field = superior
	}
}

func (s *Schema) checkType(at *AttributeType) error {
	if s.GetSyntax(at.Syntax) == nil {
		return fmt.Errorf("%w: %s has the unknown syntax %q", ErrDefinition, at.CanonicalName(), at.Syntax)
	}
	for _, rule := range []string{at.Equality, at.Ordering, at.Substring} {
		if rule != "" && s.GetMatchingRule(rule) == nil {
			return fmt.Errorf("%w: %s names the unknown matching rule %s", ErrDefinition, at.CanonicalName(), rule)
		}
	}
	return nil
}

func (s *Schema) checkClass(class *ObjectClass) error {
	for _, name := range class.Superiors {
		superior := s.GetObjectClass(name)
		if superior == nil {
			return fmt.Errorf("%w: %s names the unknown superior %s", ErrDefinition, class.CanonicalName(), name)
		}
		if s.isBelow(superior, class, nil) {
			return fmt.Errorf("%w: %s is its own superior", ErrDefinition, class.CanonicalName())
		}
		if !class.canInherit(superior) {
			return fmt.Errorf("%w: the %s class %s cannot inherit from the %s class %s",
				ErrDefinition, class.Kind, class.CanonicalName(), superior.Kind, superior.CanonicalName())
		}
	}
	for _, name := range slices.Concat(class.Must, class.May) {
		if s.GetAttributeType(name) == nil {
			return fmt.Errorf("%w: %s names the unknown attribute type %s", ErrDefinition, class.CanonicalName(), name)
		}
	}
	return nil
}

// isBelow tells if the class is the wanted one or inherits from it. Unlike
// inherits, it also ends for classes that form a circle.
func (s *Schema) isBelow(class, wanted *ObjectClass, seen []*ObjectClass) bool {
	if class == nil || slices.Contains(seen, class) {
		return false
	}
	return class == wanted || slices.ContainsFunc(class.Superiors, func(name string) bool {
		return s.isBelow(s.GetObjectClass(name), wanted, append(seen, class))
	})
}

// canInherit checks the kinds of the two classes (RFC 4512, 2.4.1 to 2.4.3).
func (oc *ObjectClass) canInherit(superior *ObjectClass) bool {
	return superior.IsAbstract() || oc.Kind == superior.Kind
}
