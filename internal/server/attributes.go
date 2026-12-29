package server

import (
	"slices"
	"strings"
)

// AttributeSelector tells which attributes of an entry a search request asks for
// (RFC 4511, 4.5.1.8).
type AttributeSelector struct {
	allUser        bool // "*" or no list at all
	allOperational bool // "+"
	names          []string
}

// NewAttributeSelector returns the selector for the attribute list of a request.
func NewAttributeSelector(requested []string) *AttributeSelector {
	selector := &AttributeSelector{allUser: len(requested) == 0}
	for _, name := range requested {
		switch name {
		case "*":
			selector.allUser = true
		case "+":
			selector.allOperational = true
		default:
			// "1.1" names no attribute, so a list with it alone selects none.
			selector.names = append(selector.names, name)
		}
	}
	return selector
}

// Selects tells if the client asked for the attribute.
func (s *AttributeSelector) Selects(name string) bool {
	if IsOperationalAttribute(name) {
		if s.allOperational {
			return true
		}
	} else if s.allUser {
		return true
	}
	return slices.ContainsFunc(s.names, func(requested string) bool { return strings.EqualFold(requested, name) })
}

// operationalAttributes are maintained by the server, so a client gets them only
// when it asks for them.
var operationalAttributes = map[string]bool{
	"createtimestamp":         true,
	"modifytimestamp":         true,
	"creatorsname":            true,
	"modifiersname":           true,
	"entrydn":                 true,
	"entryuuid":               true,
	"subschemasubentry":       true,
	"hassubordinates":         true,
	"numsubordinates":         true,
	"structuralobjectclass":   true,
	"namingcontexts":          true,
	"supportedcontrol":        true,
	"supportedextension":      true,
	"supportedfeatures":       true,
	"supportedldapversion":    true,
	"supportedsaslmechanisms": true,
	"pwdchangedtime":          true,
	"pwdaccountlockedtime":    true,
	"pwdfailuretime":          true,
	"pwdhistory":              true,
	"pwdgraceusetime":         true,
	"pwdreset":                true,
	"pwdmustchange":           true,
	"pwdpolicysubentry":       true,
}

// IsOperationalAttribute tells if the server maintains the attribute.
func IsOperationalAttribute(name string) bool {
	return operationalAttributes[strings.ToLower(name)]
}
