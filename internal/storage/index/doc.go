// Package index implements attribute indexing for the ObaDB storage engine.
//
// # Overview
//
// The IndexManager keeps one B+ tree per indexed attribute. A search uses the
// equality indexes for (uid=alice) and for a text with a known start such as
// (cn=ali*):
//
//	im, err := index.NewIndexManager(pageManager)
//	err = im.CreateIndex("employeenumber", index.IndexEquality)
//	dns, known, err := im.Candidates("uid", []byte("alice"), false, 100)
//
// # Keys
//
// An index does not hold the values but their keys, see Key. Values that differ
// only in case have one key, and a long value is cut. So an index returns every
// entry that matches and also others, and the caller compares the values.
//
// # Maintenance
//
// UpdateIndexes changes all indexes together with an entry. Fill adds the
// existing entries to a new index.
package index
