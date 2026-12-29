package backend

import (
	"cmp"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

const attrUID = "uid"

// uidValue is a uid as the entry has it, with the form that compares it.
type uidValue struct {
	text string
	form string
}

type uidRecord struct {
	dn         string
	key        schema.Key
	uid        uidValue
	rdnUID     uidValue // The uid that names the entry, or none
	isUsersOU  bool
	isGroupsOU bool
	isUserObj  bool
	isGroupObj bool
}

// uidOf returns a uid with its form. One that the rule of uid cannot compare is
// equal only to itself.
func (b *ObaBackend) uidOf(text string) uidValue {
	uid := uidValue{text: text, form: text}
	if comparison, found := b.attributeTypes().Equality(b.typeOf(attrUID)); found {
		if form, valid := comparison.Value([]byte(text)); valid {
			uid.form = form
		}
	}
	return uid
}

// namingUID returns the uid that names the entry, or none.
func (b *ObaBackend) namingUID(name schema.DN) uidValue {
	for _, value := range name.Name().Values {
		if value.Type == attrUID {
			return b.uidOf(value.Value)
		}
	}
	return uidValue{}
}

// hasAnyObjectClass tells if the entry has one of the lowercase class names.
func hasAnyObjectClass(entry *Entry, names ...string) bool {
	return slices.ContainsFunc(entry.GetAttribute("objectClass"), func(class string) bool {
		return slices.Contains(names, strings.ToLower(strings.TrimSpace(class)))
	})
}

// chooseCanonicalUIDRecord returns the record with the highest score, and the
// first key when scores are equal. The records must not be empty.
func chooseCanonicalUIDRecord(records []*uidRecord) *uidRecord {
	return slices.MinFunc(records, func(a, b *uidRecord) int {
		return cmp.Or(cmp.Compare(uidRecordScore(b), uidRecordScore(a)), cmp.Compare(a.key, b.key))
	})
}

func uidRecordScore(rec *uidRecord) int {
	score := 0
	if rec.isUsersOU {
		score += 100
	} else {
		score -= 25
	}
	if rec.isGroupsOU {
		score -= 50
	}
	if rec.isUserObj {
		score += 30
	}
	if rec.isGroupObj {
		score -= 40
	}
	if rec.rdnUID.text != "" && rec.rdnUID.form == rec.uid.form {
		score += 40
	}
	return score
}
