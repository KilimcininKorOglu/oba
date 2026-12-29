package filter

import (
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// Evaluator evaluates LDAP search filters against entries.
type Evaluator struct {
	schema *schema.Schema
}

// NewEvaluator creates a new filter evaluator with the given schema. The schema
// knows the other names and the subtypes of an attribute. If nil, a filter finds
// an attribute only by its own name.
func NewEvaluator(s *schema.Schema) *Evaluator {
	return &Evaluator{
		schema: s,
	}
}

// Evaluate tests whether an entry matches a filter.
// Returns true if the entry matches the filter, false otherwise.
func (e *Evaluator) Evaluate(filter *Filter, entry *Entry) bool {
	if filter == nil || entry == nil {
		return false
	}

	switch filter.Type {
	case FilterAnd:
		return e.evaluateAnd(filter, entry)
	case FilterOr:
		return e.evaluateOr(filter, entry)
	case FilterNot:
		return e.evaluateNot(filter, entry)
	case FilterSubstring:
		return e.evaluateSubstring(filter.Substring, entry)
	case FilterPresent:
		return e.evaluatePresent(filter.Attribute, entry)
	default:
		return e.evaluateComparison(filter, entry)
	}
}

// comparisons holds the filter types that compare each value of an attribute
// with the value of the filter.
var comparisons = map[FilterType]func(value, filterValue []byte) bool{
	FilterEquality:       matchEquality,
	FilterGreaterOrEqual: matchGreaterOrEqual,
	FilterLessOrEqual:    matchLessOrEqual,
	FilterApproxMatch:    matchApprox,
}

// evaluateComparison tests if one value of the attribute matches the filter.
// An unknown filter type matches nothing.
func (e *Evaluator) evaluateComparison(filter *Filter, entry *Entry) bool {
	match, known := comparisons[filter.Type]
	return known && slices.ContainsFunc(e.getAttributeValues(filter.Attribute, entry), func(value []byte) bool {
		return match(value, filter.Value)
	})
}

// evaluateAnd evaluates an AND filter.
// Returns true only if all children match.
func (e *Evaluator) evaluateAnd(filter *Filter, entry *Entry) bool {
	// Empty AND filter matches everything (vacuous truth)
	if len(filter.Children) == 0 {
		return true
	}

	for _, child := range filter.Children {
		if !e.Evaluate(child, entry) {
			return false
		}
	}
	return true
}

// evaluateOr evaluates an OR filter.
// Returns true if any child matches.
func (e *Evaluator) evaluateOr(filter *Filter, entry *Entry) bool {
	// Empty OR filter matches nothing
	if len(filter.Children) == 0 {
		return false
	}

	for _, child := range filter.Children {
		if e.Evaluate(child, entry) {
			return true
		}
	}
	return false
}

// evaluateNot evaluates a NOT filter.
// Returns the negation of the child filter result.
func (e *Evaluator) evaluateNot(filter *Filter, entry *Entry) bool {
	if filter.Child == nil {
		return false
	}
	return !e.Evaluate(filter.Child, entry)
}

// evaluateSubstring tests if an entry has an attribute matching the substring pattern.
func (e *Evaluator) evaluateSubstring(sf *SubstringFilter, entry *Entry) bool {
	if sf == nil {
		return false
	}

	values := e.getAttributeValues(sf.Attribute, entry)
	if values == nil {
		return false
	}

	for _, v := range values {
		if matchSubstring(v, sf.Initial, sf.Any, sf.Final) {
			return true
		}
	}
	return false
}

// evaluatePresent tests if an entry has the specified attribute.
func (e *Evaluator) evaluatePresent(attr string, entry *Entry) bool {
	values := e.getAttributeValues(attr, entry)
	return len(values) > 0
}

// getAttributeValues returns the values of the attribute and of its subtypes
// (RFC 4512, 2.5). Without a schema it looks only for the name, in any case.
func (e *Evaluator) getAttributeValues(attr string, entry *Entry) [][]byte {
	covers := func(name string) bool { return strings.EqualFold(name, attr) }
	if e.schema != nil {
		wanted, known := e.schema.Describe(attr)
		if !known {
			return nil
		}
		covers = func(name string) bool {
			description, known := e.schema.Describe(name)
			return known && e.schema.Covers(wanted, description)
		}
	}

	var found [][]byte
	for name, values := range entry.Attributes {
		if covers(name) {
			found = append(found, values...)
		}
	}
	return found
}

// GetSchema returns the evaluator's schema.
func (e *Evaluator) GetSchema() *schema.Schema {
	return e.schema
}

// SetSchema sets the evaluator's schema.
func (e *Evaluator) SetSchema(s *schema.Schema) {
	e.schema = s
}
