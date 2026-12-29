package filter

import "github.com/KilimcininKorOglu/oba/internal/schema"

// test returns the test for the values of a type. It is nil when the result is
// undefined for each value: the type has no rule for the filter, the rule cannot
// compare the value of the filter, or the server does not know the filter.
func (e *Evaluator) test(filter *Filter, at *schema.AttributeType) valueTest {
	key := testKey{filter: filter, at: at}
	test, prepared := e.tests[key]
	if !prepared {
		test = e.newTest(filter, at)
		e.tests[key] = test
	}
	return test
}

func (e *Evaluator) newTest(filter *Filter, at *schema.AttributeType) valueTest {
	switch filter.Type {
	case FilterPresent:
		return func([]byte) result { return isTrue }
	case FilterEquality, FilterApproxMatch:
		comparison, found := e.schema.Equality(at)
		return compareWith(comparison, found, filter.Value, func(value, wanted string) bool { return value == wanted })
	case FilterGreaterOrEqual:
		comparison, found := e.schema.Ordering(at)
		return compareWith(comparison, found, filter.Value, func(value, wanted string) bool { return value >= wanted })
	case FilterLessOrEqual:
		comparison, found := e.schema.Ordering(at)
		return compareWith(comparison, found, filter.Value, func(value, wanted string) bool { return value <= wanted })
	case FilterSubstring:
		return e.newSubstringTest(filter.Substring, at)
	case FilterExtensibleMatch:
		return e.newExtensibleTest(filter, at)
	}
	return nil
}

// newExtensibleTest compares by the rule of the filter, or for equality when it
// names none. Without a type it only tells if the rule can read the value.
func (e *Evaluator) newExtensibleTest(filter *Filter, at *schema.AttributeType) valueTest {
	if filter.Rule == "" {
		comparison, found := e.schema.Equality(at)
		return compareWith(comparison, found, filter.Value, func(value, wanted string) bool { return value == wanted })
	}
	rule, known := e.schema.Rule(filter.Rule)
	if !known || at != nil && !rule.Suits(at) {
		return nil
	}
	comparison, matches, valid := rule.Test(filter.Value)
	if !valid {
		return nil
	}
	return testForms(comparison, matches)
}

// compareWith returns the test that compares the forms of the values.
func compareWith(comparison schema.Comparison, found bool, text []byte, matches func(value, wanted string) bool) valueTest {
	if !found {
		return nil
	}
	wanted, valid := comparison.Assertion(text)
	if !valid {
		return nil
	}
	return testForms(comparison, func(value string) bool { return matches(value, wanted) })
}

func (e *Evaluator) newSubstringTest(text *SubstringFilter, at *schema.AttributeType) valueTest {
	substrings, found := e.schema.Substrings(at)
	if text == nil || !found {
		return nil
	}
	pattern, valid := substrings.Pattern(text.Initial, text.Any, text.Final)
	if !valid {
		return nil
	}
	return testForms(substrings.Comparison, pattern.Matches)
}

// testForms returns the test that gives the form of each value to matches. A
// stored value without a form is undefined.
func testForms(comparison schema.Comparison, matches func(value string) bool) valueTest {
	return func(value []byte) result {
		prepared, valid := comparison.Value(value)
		if !valid {
			return isUndefined
		}
		return resultOf(matches(prepared))
	}
}
