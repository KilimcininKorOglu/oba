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
	wanted, known := e.wantedBy(filter)
	if !known {
		return isUndefined
	}
	found := isFalse
	if e.test(filter, wanted.Type) == nil {
		found = isUndefined
	}
	for name, values := range entry.Attributes {
		found = max(found, e.evaluateAttribute(filter, wanted, name, values))
	}
	if filter.DNAttributes {
		found = max(found, e.evaluateName(filter, wanted, entry.DN))
	}
	return found
}

// wantedBy returns the attribute of the filter. It has no type when the filter
// names only a rule.
func (e *Evaluator) wantedBy(filter *Filter) (schema.Description, bool) {
	if filter.Type == FilterExtensibleMatch && filter.Attribute == "" && filter.Rule != "" {
		return schema.Description{}, true
	}
	return e.schema.Describe(attributeOf(filter))
}

func (e *Evaluator) evaluateAttribute(filter *Filter, wanted schema.Description, name string, values [][]byte) result {
	description, known := e.schema.Describe(name)
	if !known {
		return isFalse
	}
	if wanted.Type == nil {
		if e.test(filter, description.Type) == nil {
			return isFalse // The rule does not suit this attribute.
		}
	} else if !e.schema.Covers(wanted, description) {
		return isFalse
	}
	return testValues(e.test(filter, description.Type), values)
}

// evaluateName compares the values in the DN of the entry and of those above it.
func (e *Evaluator) evaluateName(filter *Filter, wanted schema.Description, text string) result {
	dn, err := e.schema.ParseDN(text)
	if err != nil {
		return isUndefined
	}
	found := isFalse
	for level := range dn.Depth() {
		for _, value := range dn.Above(level).Name().Values {
			found = max(found, e.evaluateAttribute(filter, wanted, value.Type, [][]byte{[]byte(value.Value)}))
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
