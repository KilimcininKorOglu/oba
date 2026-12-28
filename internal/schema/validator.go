// Package schema provides LDAP schema validation for the Oba LDAP server.
package schema

import (
	"fmt"
	"slices"
	"strings"
)

// Validation error codes
const (
	// ErrObjectClassViolation indicates an object class constraint violation.
	ErrObjectClassViolation = iota
	// ErrUndefinedAttributeType indicates an attribute type is not defined in the schema.
	ErrUndefinedAttributeType
	// ErrInvalidAttributeSyntax indicates an attribute value does not match its syntax.
	ErrInvalidAttributeSyntax
	// ErrMissingRequiredAttribute indicates a required (MUST) attribute is missing.
	ErrMissingRequiredAttribute
	// ErrSingleValueViolation indicates a single-value attribute has multiple values.
	ErrSingleValueViolation
	// ErrNoUserModification indicates an attempt to modify a read-only attribute.
	ErrNoUserModification
)

// ValidationError represents a schema validation error.
type ValidationError struct {
	Code    int
	Message string
	Attr    string
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	if e.Attr != "" {
		return fmt.Sprintf("%s: %s", e.Message, e.Attr)
	}
	return e.Message
}

// NewValidationError creates a new ValidationError with the given code and message.
func NewValidationError(code int, message string) *ValidationError {
	return &ValidationError{
		Code:    code,
		Message: message,
	}
}

// NewValidationErrorWithAttr creates a new ValidationError with the given code, message, and attribute.
func NewValidationErrorWithAttr(code int, message, attr string) *ValidationError {
	return &ValidationError{
		Code:    code,
		Message: message,
		Attr:    attr,
	}
}

// Entry represents an LDAP entry for validation.
// This is a simplified interface to avoid circular dependencies.
type Entry struct {
	DN         string
	Attributes map[string][][]byte
}

// NewEntry creates a new Entry with the given DN.
func NewEntry(dn string) *Entry {
	return &Entry{
		DN:         dn,
		Attributes: make(map[string][][]byte),
	}
}

// SetAttribute sets an attribute value on the entry.
func (e *Entry) SetAttribute(name string, values ...[]byte) {
	e.Attributes[name] = values
}

// SetStringAttribute sets a string attribute value on the entry.
func (e *Entry) SetStringAttribute(name string, values ...string) {
	byteValues := make([][]byte, len(values))
	for i, v := range values {
		byteValues[i] = []byte(v)
	}
	e.Attributes[name] = byteValues
}

// GetAttribute returns the values for an attribute.
func (e *Entry) GetAttribute(name string) [][]byte {
	return e.Attributes[name]
}

// GetAll returns all string values for an attribute.
func (e *Entry) GetAll(name string) []string {
	values := e.Attributes[name]
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	for i, v := range values {
		result[i] = string(v)
	}
	return result
}

// Has checks if the entry has the given attribute.
func (e *Entry) Has(name string) bool {
	values, ok := e.Attributes[name]
	return ok && len(values) > 0
}

// Clone creates a deep copy of the entry.
func (e *Entry) Clone() *Entry {
	if e == nil {
		return nil
	}

	clone := &Entry{
		DN:         e.DN,
		Attributes: make(map[string][][]byte, len(e.Attributes)),
	}

	for k, v := range e.Attributes {
		values := make([][]byte, len(v))
		for i, val := range v {
			values[i] = make([]byte, len(val))
			copy(values[i], val)
		}
		clone.Attributes[k] = values
	}

	return clone
}

// ModificationType represents the type of modification operation.
type ModificationType int

const (
	// ModAdd adds values to an attribute.
	ModAdd ModificationType = iota
	// ModDelete removes values from an attribute.
	ModDelete
	// ModReplace replaces all values of an attribute.
	ModReplace
)

// Modification represents a single modification to an entry.
type Modification struct {
	Type   ModificationType
	Attr   string
	Values [][]byte
}

// NewModification creates a new Modification.
func NewModification(modType ModificationType, attr string, values ...[]byte) *Modification {
	return &Modification{
		Type:   modType,
		Attr:   attr,
		Values: values,
	}
}

// NewStringModification creates a new Modification with string values.
func NewStringModification(modType ModificationType, attr string, values ...string) *Modification {
	byteValues := make([][]byte, len(values))
	for i, v := range values {
		byteValues[i] = []byte(v)
	}
	return &Modification{
		Type:   modType,
		Attr:   attr,
		Values: byteValues,
	}
}

// Validator validates LDAP entries against a schema.
type Validator struct {
	schema *Schema
}

// NewValidator creates a new Validator with the given schema.
func NewValidator(schema *Schema) *Validator {
	return &Validator{
		schema: schema,
	}
}

// ValidateEntry validates an entry against the schema.
// It checks:
// 1. Entry must have objectClass attribute
// 2. At least one structural object class required
// 3. All required (MUST) attributes present
// 4. All attributes allowed by MAY or MUST
// 5. Single-value attributes have at most one value
// 6. Attribute values match syntax
func (v *Validator) ValidateEntry(entry *Entry) error {
	if entry == nil {
		return NewValidationError(ErrObjectClassViolation, "entry is nil")
	}

	// 1. Get all object classes
	classes := entry.GetAll("objectClass")
	if len(classes) == 0 {
		return NewValidationError(ErrObjectClassViolation, "objectClass required")
	}

	// 2. Read the object classes
	must, may, err := v.classAttributes(classes)
	if err != nil {
		return err
	}

	// 3. Check required attributes
	for attr := range must {
		if !v.hasAttributeCaseInsensitive(entry, attr) {
			return NewValidationErrorWithAttr(ErrMissingRequiredAttribute, "missing required attribute", attr)
		}
	}

	// 4. Check all attributes are allowed
	for attr := range entry.Attributes {
		name := strings.ToLower(attr)
		if !must[name] && !may[name] && !v.isAlwaysAllowed(attr) {
			return NewValidationErrorWithAttr(ErrUndefinedAttributeType, "attribute not allowed by objectClass", attr)
		}
	}

	return v.validateValues(entry)
}

// isAlwaysAllowed reports whether every entry can have the attribute.
func (v *Validator) isAlwaysAllowed(attr string) bool {
	return strings.EqualFold(attr, "objectClass") || v.isOperational(attr)
}

// classAttributes returns the lowercase names of the MUST and MAY attributes of
// the classes, inherited ones included. One class must be structural.
func (v *Validator) classAttributes(classes []string) (must, may map[string]bool, err error) {
	must = make(map[string]bool)
	may = make(map[string]bool)
	hasStructural := false

	for _, className := range classes {
		oc := v.schema.GetObjectClass(className)
		if oc == nil {
			return nil, nil, NewValidationErrorWithAttr(ErrObjectClassViolation, "unknown objectClass", className)
		}
		if oc.IsStructural() {
			hasStructural = true
		}
		for _, attr := range v.schema.GetAllMustAttributes(className) {
			must[strings.ToLower(attr)] = true
		}
		for _, attr := range v.schema.GetAllMayAttributes(className) {
			may[strings.ToLower(attr)] = true
		}
	}

	if !hasStructural {
		return nil, nil, NewValidationError(ErrObjectClassViolation, "at least one structural objectClass required")
	}
	return must, may, nil
}

// validateValues checks the number and the syntax of the attribute values.
func (v *Validator) validateValues(entry *Entry) error {
	// 5. Check single-value constraints
	for attr, values := range entry.Attributes {
		at := v.schema.GetAttributeType(attr)
		if at != nil && at.SingleValue && len(values) > 1 {
			return NewValidationErrorWithAttr(ErrSingleValueViolation, "single-value attribute has multiple values", attr)
		}
	}

	// 6. Validate attribute syntax
	for attr, values := range entry.Attributes {
		if err := v.validateAttributeSyntax(attr, values); err != nil {
			return err
		}
	}

	return nil
}

// ValidateModification validates a modification against the schema.
// It applies the modifications to a copy of the entry and validates the result.
func (v *Validator) ValidateModification(entry *Entry, mods []Modification) error {
	if entry == nil {
		return NewValidationError(ErrObjectClassViolation, "entry is nil")
	}

	// Create a copy of the entry to apply modifications
	modified := entry.Clone()

	// Apply modifications
	for _, mod := range mods {
		if err := v.modify(modified, mod); err != nil {
			return err
		}
	}

	// Validate the modified entry
	return v.ValidateEntry(modified)
}

// modify checks one modification and applies it to the entry.
func (v *Validator) modify(entry *Entry, mod Modification) error {
	// Check if attribute is read-only (NO-USER-MODIFICATION)
	at := v.schema.GetAttributeType(mod.Attr)
	if at != nil && at.NoUserMod {
		return NewValidationErrorWithAttr(ErrNoUserModification, "attribute is read-only", mod.Attr)
	}

	entry.apply(mod)

	// Validate single-value constraint after modification
	if at != nil && at.SingleValue && len(entry.GetAttribute(mod.Attr)) > 1 {
		return NewValidationErrorWithAttr(ErrSingleValueViolation, "single-value attribute has multiple values", mod.Attr)
	}

	// Validate syntax for added/replaced values
	if mod.Type == ModAdd || mod.Type == ModReplace {
		return v.validateAttributeSyntax(mod.Attr, mod.Values)
	}
	return nil
}

// apply changes the entry. An attribute without values is removed.
func (e *Entry) apply(mod Modification) {
	values := mod.Values
	switch mod.Type {
	case ModAdd:
		values = append(e.GetAttribute(mod.Attr), mod.Values...)
	case ModDelete:
		values = remainingValues(e.GetAttribute(mod.Attr), mod.Values)
	}
	if len(values) == 0 && mod.Type != ModAdd {
		delete(e.Attributes, mod.Attr)
		return
	}
	e.SetAttribute(mod.Attr, values...)
}

// remainingValues returns the existing values that are not in deleted. An empty
// deleted list removes all values.
func remainingValues(existing, deleted [][]byte) [][]byte {
	if len(deleted) == 0 {
		return nil
	}
	return slices.DeleteFunc(existing, func(value []byte) bool {
		return slices.ContainsFunc(deleted, func(d []byte) bool { return bytesEqual(value, d) })
	})
}

// isOperational checks if an attribute is an operational attribute.
func (v *Validator) isOperational(attr string) bool {
	at := v.schema.GetAttributeType(attr)
	if at == nil {
		return false
	}
	return at.IsOperational()
}

// hasAttributeCaseInsensitive checks if the entry has an attribute (case-insensitive).
func (v *Validator) hasAttributeCaseInsensitive(entry *Entry, attrLower string) bool {
	for attr := range entry.Attributes {
		if strings.ToLower(attr) == attrLower {
			values := entry.Attributes[attr]
			if len(values) > 0 {
				return true
			}
		}
	}
	return false
}

// validateAttributeSyntax validates attribute values against their syntax.
func (v *Validator) validateAttributeSyntax(attr string, values [][]byte) error {
	// Get the effective syntax for this attribute
	syntaxOID := v.schema.GetEffectiveSyntax(attr)
	if syntaxOID == "" {
		// No syntax defined, skip validation
		return nil
	}

	// Get the syntax definition
	syntax := v.schema.GetSyntax(syntaxOID)
	if syntax == nil || !syntax.HasValidator() {
		// No validator defined, skip validation
		return nil
	}

	// Validate each value
	for _, value := range values {
		if !syntax.Validate(value) {
			return NewValidationErrorWithAttr(ErrInvalidAttributeSyntax, "invalid attribute syntax", attr)
		}
	}

	return nil
}

// bytesEqual compares two byte slices for equality.
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// GetSchema returns the validator's schema.
func (v *Validator) GetSchema() *Schema {
	return v.schema
}
