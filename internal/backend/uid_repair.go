package backend

import (
	"cmp"
	"slices"
	"strings"
)

type uidRecord struct {
	dn         string
	uid        string
	rdnAttr    string
	rdnValue   string
	isUsersOU  bool
	isGroupsOU bool
	isUserObj  bool
	isGroupObj bool
}

func parseDNFirstRDN(dn string) (string, string) {
	rdn, _, _ := strings.Cut(dn, ",")
	name, value, found := strings.Cut(rdn, "=")
	if !found {
		return "", ""
	}
	return strings.ToLower(strings.TrimSpace(name)), strings.ToLower(strings.TrimSpace(value))
}

func isUnderOU(dn, ou string) bool {
	parts := strings.Split(strings.ToLower(dn), ",")
	target := "ou=" + strings.ToLower(strings.TrimSpace(ou))
	for _, p := range parts {
		if strings.TrimSpace(p) == target {
			return true
		}
	}
	return false
}

// hasAnyObjectClass tells if the entry has one of the lowercase class names.
func hasAnyObjectClass(entry *Entry, names ...string) bool {
	return slices.ContainsFunc(entry.GetAttribute("objectClass"), func(class string) bool {
		return slices.Contains(names, strings.ToLower(strings.TrimSpace(class)))
	})
}

// chooseCanonicalUIDRecord returns the record with the highest score, and the
// first DN when scores are equal. The records must not be empty.
func chooseCanonicalUIDRecord(records []*uidRecord) *uidRecord {
	return slices.MinFunc(records, func(a, b *uidRecord) int {
		return cmp.Or(cmp.Compare(uidRecordScore(b), uidRecordScore(a)), strings.Compare(a.dn, b.dn))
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
	if rec.rdnAttr == "uid" && rec.rdnValue == strings.ToLower(rec.uid) {
		score += 40
	}
	return score
}
