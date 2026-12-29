package backend

import (
	"cmp"
	"maps"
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
	names      []string   // The attributes that hold the uids: uid with any options
	uids       []uidValue // Each form once
	rdnUID     uidValue   // The uid that names the entry, or none
	isUsersOU  bool
	isGroupsOU bool
	isUserObj  bool
	isGroupObj bool
}

// has tells if the entry has the uid with this form.
func (rec *uidRecord) has(form string) bool {
	return slices.ContainsFunc(rec.uids, func(uid uidValue) bool { return uid.form == form })
}

// text returns the uids for a report.
func (rec *uidRecord) text() string {
	texts := make([]string, len(rec.uids))
	for i, uid := range rec.uids {
		texts[i] = uid.text
	}
	return strings.Join(texts, ", ")
}

// readUIDs takes the uids of the entry. An option does not change the attribute,
// so "uid;x-old" counts too.
func (b *ObaBackend) readUIDs(rec *uidRecord, entry *Entry) {
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		if base, _, _ := strings.Cut(name, ";"); base != attrUID {
			continue
		}
		rec.names = append(rec.names, name)
		for _, text := range entry.Attributes[name] {
			if uid := b.uidOf(strings.TrimSpace(text)); uid.text != "" && !rec.has(uid.form) {
				rec.uids = append(rec.uids, uid)
			}
		}
	}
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

// chooseCanonicalUIDRecord returns the record that keeps the uid with this form:
// the one with the highest score, and the first key when scores are equal. The
// records must not be empty.
func chooseCanonicalUIDRecord(records []*uidRecord, form string) *uidRecord {
	return slices.MinFunc(records, func(a, b *uidRecord) int {
		return cmp.Or(cmp.Compare(uidRecordScore(b, form), uidRecordScore(a, form)), cmp.Compare(a.key, b.key))
	})
}

func uidRecordScore(rec *uidRecord, form string) int {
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
	if rec.rdnUID.text != "" && rec.rdnUID.form == form {
		score += 40
	}
	return score
}
