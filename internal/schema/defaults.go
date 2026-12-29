package schema

// The built-in definitions are in the standard_*.go files, grouped by their
// source. Their form is that of RFC 4512, 4.1.

// loadStandardDefinitions adds the built-in definitions to the schema.
func loadStandardDefinitions(s *Schema) error {
	if err := addDefinitions(standardSyntaxes, parseSyntaxDef, s.AddSyntax); err != nil {
		return err
	}
	if err := addDefinitions(standardMatchingRules, parseMatchingRule, s.AddMatchingRule); err != nil {
		return err
	}
	for _, definitions := range standardAttributeTypes {
		if err := addDefinitions(definitions, parseAttributeType, s.AddAttributeType); err != nil {
			return err
		}
	}
	for _, definitions := range standardObjectClasses {
		if err := addDefinitions(definitions, parseObjectClass, s.AddObjectClass); err != nil {
			return err
		}
	}
	return nil
}

func addDefinitions[T any](definitions []string, parse func(string) (T, error), add func(T)) error {
	for _, definition := range definitions {
		if err := addDefinition(definition, parse, add); err != nil {
			return err
		}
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
