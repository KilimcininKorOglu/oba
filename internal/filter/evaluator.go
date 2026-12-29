package filter

import (
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// result is the result of a filter (RFC 4511, 4.5.1.7). The order of the values
// makes "and" the least and "or" the greatest result of the parts.
type result int

const (
	isFalse result = iota
	isUndefined
	isTrue
)

func resultOf(matches bool) result {
	if matches {
		return isTrue
	}
	return isFalse
}

// Evaluator evaluates LDAP search filters against entries. It keeps the prepared
// values of the filters, so use one for all entries of a search and not longer.
// Only one goroutine may use it.
type Evaluator struct {
	schema *schema.Schema
	tests  map[testKey]valueTest
}

// testKey names a part of a filter and the type of the values to compare.
type testKey struct {
	filter *Filter
	at     *schema.AttributeType
}

// valueTest compares a stored value with the value of a filter.
type valueTest func(value []byte) result

// NewEvaluator creates a filter evaluator with the given schema. The schema knows
// the names, the subtypes and the matching rules of an attribute. Without one the
// built-in schema applies.
func NewEvaluator(s *schema.Schema) *Evaluator {
	if s == nil {
		s = schema.Default()
	}
	return &Evaluator{schema: s, tests: make(map[testKey]valueTest)}
}

// Evaluate tells if the entry matches the filter. A filter with an undefined
// result does not match.
func (e *Evaluator) Evaluate(filter *Filter, entry *Entry) bool {
	return entry != nil && e.evaluate(filter, entry) == isTrue
}

func (e *Evaluator) evaluate(filter *Filter, entry *Entry) result {
	if filter == nil {
		return isUndefined
	}
	switch filter.Type {
	case FilterAnd:
		all := isTrue
		for _, child := range filter.Children {
			all = min(all, e.evaluate(child, entry))
		}
		return all
	case FilterOr:
		anyOf := isFalse
		for _, child := range filter.Children {
			anyOf = max(anyOf, e.evaluate(child, entry))
		}
		return anyOf
	case FilterNot:
		return isTrue - e.evaluate(filter.Child, entry)
	}
	return e.evaluateItem(filter, entry)
}

// evaluateItem compares the attribute and its subtypes with the filter (RFC 4512,
// 2.5.2.1). An unknown attribute gives an undefined result, and so does a value
// that the rule of the attribute cannot compare, also when the entry does not
// have the attribute.
func (e *Evaluator) evaluateItem(filter *Filter, entry *Entry) result {
	wanted, known := e.schema.Describe(attributeOf(filter))
	if !known {
		return isUndefined
	}
	found := isFalse
	if e.test(filter, wanted.Type) == nil {
		found = isUndefined
	}
	for name, values := range entry.Attributes {
		description, known := e.schema.Describe(name)
		if known && e.schema.Covers(wanted, description) {
			found = max(found, testValues(e.test(filter, description.Type), values))
		}
	}
	return found
}

func testValues(test valueTest, values [][]byte) result {
	if test == nil {
		return isUndefined
	}
	found := isFalse
	for _, value := range values {
		found = max(found, test(value))
	}
	return found
}

func attributeOf(filter *Filter) string {
	if filter.Type == FilterSubstring && filter.Substring != nil {
		return filter.Substring.Attribute
	}
	return filter.Attribute
}
