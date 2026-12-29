package schema

// The built-in definitions are in the standard_*.go files, grouped by their
// source. Their form is that of RFC 4512, 4.1.

// LoadDefaultSchema returns a new copy of the built-in schema.
func LoadDefaultSchema() *Schema {
	s, err := standardSchema()
	if err != nil {
		// The definitions are constants, so only a programming error fails.
		panic("schema: invalid built-in definition: " + err.Error())
	}
	return s
}

func standardSchema() (*Schema, error) {
	s := NewSchema()
	if err := parseEach(standardSyntaxes, parseSyntaxDef, s.AddSyntax); err != nil {
		return nil, err
	}
	if err := parseEach(standardMatchingRules, parseMatchingRule, s.AddMatchingRule); err != nil {
		return nil, err
	}
	var types []*AttributeType
	for _, definitions := range standardAttributeTypes {
		if err := parseEach(definitions, parseAttributeType, func(at *AttributeType) { types = append(types, at) }); err != nil {
			return nil, err
		}
	}
	var classes []*ObjectClass
	for _, definitions := range standardObjectClasses {
		if err := parseEach(definitions, parseObjectClass, func(oc *ObjectClass) { classes = append(classes, oc) }); err != nil {
			return nil, err
		}
	}
	return s, s.add(types, classes)
}

func parseEach[T any](definitions []string, parse func(string) (T, error), add func(T)) error {
	for _, text := range definitions {
		definition, err := parse(text)
		if err != nil {
			return err
		}
		add(definition)
	}
	return nil
}

var standardAttributeTypes = [][]string{
	coreAttributeTypes,
	ownAttributeTypes,
	userAttributeTypes,
	cosineAttributeTypes,
	personAttributeTypes,
	certificateAttributeTypes,
	networkAttributeTypes,
}

var standardObjectClasses = [][]string{
	coreObjectClasses,
	userObjectClasses,
	cosineObjectClasses,
	personObjectClasses,
	certificateObjectClasses,
	networkObjectClasses,
}
