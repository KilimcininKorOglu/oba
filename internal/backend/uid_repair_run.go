package backend

import (
	"cmp"
	"errors"
	"maps"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// UIDRepairAction describes one repair operation.
type UIDRepairAction struct {
	DN      string `json:"dn"`
	UID     string `json:"uid"`
	Action  string `json:"action"`
	Reason  string `json:"reason"`
	Applied bool   `json:"applied"`
	Error   string `json:"error,omitempty"`
}

// UIDRepairReport summarizes a UID uniqueness repair run.
type UIDRepairReport struct {
	DryRun         bool               `json:"dryRun"`
	ScannedEntries int                `json:"scannedEntries"`
	UIDEntries     int                `json:"uidEntries"`
	DuplicateUIDs  int                `json:"duplicateUIDs"`
	Fixed          int                `json:"fixed"`
	Failed         int                `json:"failed"`
	Actions        []*UIDRepairAction `json:"actions"`
}

// uidRepair is one run of RepairUIDUniqueness. A dry run follows the same steps
// and announces them, but changes no entry.
type uidRepair struct {
	backend *ObaBackend
	bindDN  string
	report  *UIDRepairReport
	// byUID holds the user entries that exist after the steps so far, by the form
	// of their uid.
	byUID map[string][]*uidRecord
}

// RepairUIDUniqueness repairs inconsistent uid data and duplicate uid values.
// Rules:
// 1. Entries outside ou=users do not keep uid (attribute removed).
// 2. For users where RDN is uid=... but uid attribute mismatches, uid is replaced with RDN value.
// 3. Remaining duplicates are resolved deterministically by keeping one canonical entry and deleting others.
func (b *ObaBackend) RepairUIDUniqueness(dryRun bool, bindDN string) (*UIDRepairReport, error) {
	entries, err := b.Search("", int(storage.ScopeSubtree), nil)
	if err != nil {
		return nil, err
	}
	records, err := b.collectUIDRecords(entries)
	if err != nil {
		return nil, err
	}

	r := &uidRepair{
		backend: b,
		bindDN:  bindDN,
		report: &UIDRepairReport{
			DryRun:         dryRun,
			ScannedEntries: len(entries),
			UIDEntries:     len(records),
			Actions:        make([]*UIDRepairAction, 0),
		},
		byUID: make(map[string][]*uidRecord),
	}
	users := r.removeUIDOutsideUsers(records)
	r.matchUIDToRDN(users)
	r.deleteDuplicates()
	return r.report, nil
}

// collectUIDRecords returns the entries that have a uid, sorted by their keys so
// that every run takes the same steps.
func (b *ObaBackend) collectUIDRecords(entries []*Entry) ([]*uidRecord, error) {
	var records []*uidRecord
	for _, e := range entries {
		name, err := b.entryName(e.DN)
		if err != nil {
			return nil, err
		}
		key := name.Key()
		rec := &uidRecord{
			dn:         e.DN,
			key:        key,
			rdnUID:     b.namingUID(name),
			isUsersOU:  isInUnit(key, usersUnit),
			isGroupsOU: isInUnit(key, groupsUnit),
			isUserObj:  hasAnyObjectClass(e, "inetorgperson", "person", "organizationalperson", "posixaccount"),
			isGroupObj: hasAnyObjectClass(e, "groupofnames", "groupofuniquenames", "posixgroup"),
		}
		if b.readUIDs(rec, e); len(rec.uids) > 0 {
			records = append(records, rec)
		}
	}
	slices.SortFunc(records, func(a, b *uidRecord) int { return cmp.Compare(a.key, b.key) })
	return records, nil
}

// removeUIDOutsideUsers removes the uid of entries that are not below ou=users,
// and returns the entries that are.
func (r *uidRepair) removeUIDOutsideUsers(records []*uidRecord) []*uidRecord {
	var users []*uidRecord
	for _, rec := range records {
		if rec.isUsersOU {
			users = append(users, rec)
			r.remember(rec)
			continue
		}
		r.apply(rec, "remove_uid", "uid attribute outside ou=users", func() error {
			return r.backend.ModifyWithBindDN(rec.dn, removals(rec), r.bindDN)
		})
	}
	return users
}

// removals returns the changes that remove every uid of the entry.
func removals(rec *uidRecord) []Modification {
	changes := make([]Modification, len(rec.names))
	for i, name := range rec.names {
		changes[i] = Modification{Type: ModDelete, Attribute: name}
	}
	return changes
}

// matchUIDToRDN gives an entry with a uid RDN the uid of that RDN, unless it is one
// of its uids already. When another entry has that uid, the entry is deleted.
func (r *uidRepair) matchUIDToRDN(users []*uidRecord) {
	for _, rec := range users {
		if rec.rdnUID.text == "" || rec.has(rec.rdnUID.form) {
			continue
		}
		if len(r.byUID[rec.rdnUID.form]) > 0 {
			r.deleteEntry(rec, "uid attribute conflicts with RDN and target uid already exists")
			continue
		}
		replaced := r.apply(rec, "replace_uid", "uid attribute mismatched with RDN; replaced with uid RDN value", func() error {
			changes := append(removals(rec), Modification{Type: ModAdd, Attribute: attrUID, Values: []string{rec.rdnUID.text}})
			return r.backend.ModifyWithBindDN(rec.dn, changes, r.bindDN)
		})
		if replaced {
			r.forget(rec)
			rec.names, rec.uids = []string{attrUID}, []uidValue{rec.rdnUID}
			r.remember(rec)
		}
	}
}

// deleteDuplicates keeps the canonical entry of every uid and deletes the others.
func (r *uidRepair) deleteDuplicates() {
	for _, uid := range slices.Sorted(maps.Keys(r.byUID)) {
		group := slices.Clone(r.byUID[uid])
		if len(group) <= 1 {
			continue
		}
		r.report.DuplicateUIDs++

		keep := chooseCanonicalUIDRecord(group, uid)
		for _, rec := range group {
			if rec != keep {
				r.deleteEntry(rec, "duplicate uid; deterministic canonical entry kept: "+keep.dn)
			}
		}
	}
}

// deleteEntry deletes the entry. An entry that is already gone needs no repair.
func (r *uidRepair) deleteEntry(rec *uidRecord, reason string) {
	deleted := r.apply(rec, "delete_entry", reason, func() error {
		if err := r.backend.Delete(rec.dn); !errors.Is(err, ErrEntryNotFound) {
			return err
		}
		return nil
	})
	if deleted {
		r.forget(rec)
	}
}

// remember adds the entry to the entries that have its uids.
func (r *uidRepair) remember(rec *uidRecord) {
	for _, uid := range rec.uids {
		r.byUID[uid.form] = append(r.byUID[uid.form], rec)
	}
}

// forget takes the entry out of the entries that have its uids.
func (r *uidRepair) forget(rec *uidRecord) {
	for _, uid := range rec.uids {
		r.byUID[uid.form] = slices.DeleteFunc(r.byUID[uid.form], func(other *uidRecord) bool { return other == rec })
	}
}

// apply reports the action, and runs it unless this is a dry run. It tells if
// the later steps can take the action as done.
func (r *uidRepair) apply(rec *uidRecord, name, reason string, repair func() error) bool {
	action := &UIDRepairAction{DN: rec.dn, UID: rec.text(), Action: name, Reason: reason}
	r.report.Actions = append(r.report.Actions, action)
	if r.report.DryRun {
		return true
	}
	if err := repair(); err != nil {
		action.Error = err.Error()
		r.report.Failed++
		return false
	}
	action.Applied = true
	r.report.Fixed++
	return true
}
