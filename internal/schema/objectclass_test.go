package schema

import "testing"

func TestObjectClassKindString(t *testing.T) {
	tests := []struct {
		kind     ObjectClassKind
		expected string
	}{
		{ObjectClassAbstract, "ABSTRACT"},
		{ObjectClassStructural, "STRUCTURAL"},
		{ObjectClassAuxiliary, "AUXILIARY"},
		{ObjectClassKind(99), "UNKNOWN"},
	}

	for _, tt := range tests {
		result := tt.kind.String()
		if result != tt.expected {
			t.Errorf("ObjectClassKind(%d).String() = %s, want %s", tt.kind, result, tt.expected)
		}
	}
}

func TestNewObjectClass(t *testing.T) {
	oc := NewObjectClass("2.5.6.6", "person")

	if oc.OID != "2.5.6.6" {
		t.Errorf("expected OID '2.5.6.6', got '%s'", oc.OID)
	}
	if oc.Name != "person" {
		t.Errorf("expected Name 'person', got '%s'", oc.Name)
	}
	if len(oc.Names) != 1 || oc.Names[0] != "person" {
		t.Error("Names should contain the primary name")
	}
	if oc.Kind != ObjectClassStructural {
		t.Error("default Kind should be ObjectClassStructural")
	}
	if oc.Must == nil {
		t.Error("Must should be initialized")
	}
	if oc.May == nil {
		t.Error("May should be initialized")
	}
}

func TestObjectClassKindChecks(t *testing.T) {
	oc := NewObjectClass("2.5.6.6", "person")

	// Default is structural
	if !oc.IsStructural() {
		t.Error("default should be structural")
	}
	if oc.IsAbstract() {
		t.Error("should not be abstract")
	}
	if oc.IsAuxiliary() {
		t.Error("should not be auxiliary")
	}

	// Test abstract
	oc.Kind = ObjectClassAbstract
	if !oc.IsAbstract() {
		t.Error("should be abstract")
	}
	if oc.IsStructural() {
		t.Error("should not be structural")
	}

	// Test auxiliary
	oc.Kind = ObjectClassAuxiliary
	if !oc.IsAuxiliary() {
		t.Error("should be auxiliary")
	}
	if oc.IsStructural() {
		t.Error("should not be structural")
	}
}
