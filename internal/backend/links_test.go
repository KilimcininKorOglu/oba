package backend

import (
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md, "Links Between Entries".

const (
	linkTeamDN   = "ou=team," + testUsersDN
	linkMemberDN = "uid=carol," + linkTeamDN
	linkGroupDN  = "cn=staff,ou=groups," + testBaseDN
)

func newGroup(dn string, members ...string) *Entry {
	group := NewEntry(dn)
	group.SetAttribute("objectClass", "groupOfNames")
	group.SetAttribute("member", members...)
	return group
}

// newLinkedDirectory has a team with carol and dave, whose manager is carol, and a
// group with alice and carol.
func newLinkedDirectory(t *testing.T, rules ...*acl.ACL) *ObaBackend {
	t.Helper()
	b := newSecuredDirectory(t, rules...)
	team := NewEntry(linkTeamDN)
	team.SetAttribute("objectClass", "organizationalUnit")
	team.SetAttribute("seeAlso", linkTeamDN, linkMemberDN)
	testutil.NoError(t, b.Add(team))
	testutil.NoError(t, b.Add(newUser(linkMemberDN, "carol")))
	dave := newUser("uid=dave,"+linkTeamDN, "dave")
	dave.SetAttribute("manager", linkMemberDN)
	testutil.NoError(t, b.Add(dave))
	testutil.NoError(t, b.Add(newGroup(linkGroupDN, testAliceDN, "UID=Carol, OU=Team,"+testUsersDN)))
	return b
}

func TestLinksFollowAMove(t *testing.T) {
	const crew = "ou=crew," + testUsersDN
	b := newLinkedDirectory(t)
	s := b.As(testRootDN).WithExtras(Extras{Before: CopyRequest{Wanted: true}, After: CopyRequest{Wanted: true, Attributes: []string{"seeAlso"}}})
	testutil.NoError(t, s.ModifyDN(&ModifyDNRequest{DN: linkTeamDN, NewRDN: "ou=crew", DeleteOldRDN: true}))

	// The name that did not change keeps the spelling of the link.
	checkValues(t, b, linkGroupDN, "member", testAliceDN, "UID=Carol,"+crew)
	checkValues(t, b, "uid=dave,"+crew, "manager", "uid=carol,"+crew)
	checkValues(t, b, crew, "seeAlso", crew, "uid=carol,"+crew)
	checkValues(t, b, linkGroupDN, "modifiersName", testRootDN)
	checkDNs(t, "links in the copy", s.Copies().After.GetAttribute("seeAlso"), crew, "uid=carol,"+crew)
}

// RFC 4512, 2.2: no two values of an attribute are equal.
func TestMovedLinkStaysOnce(t *testing.T) {
	const renamed = "uid=caroline," + linkTeamDN
	b := newLinkedDirectory(t)
	testutil.NoError(t, b.Modify(linkGroupDN, []Modification{change(ModAdd, "member", renamed)}))
	testutil.NoError(t, b.As(testRootDN).ModifyDN(&ModifyDNRequest{DN: linkMemberDN, NewRDN: "uid=caroline", DeleteOldRDN: true}))
	checkValues(t, b, linkGroupDN, "member", testAliceDN, renamed)
}

func TestLinksGoWithADelete(t *testing.T) {
	b := newLinkedDirectory(t)
	s := b.As(testRootDN).WithExtras(Extras{Before: CopyRequest{Wanted: true}})
	testutil.NoError(t, s.Delete(linkMemberDN))
	testutil.Equal(t, "DN of the copy", s.Copies().Before.DN, linkMemberDN)
	checkValues(t, b, linkGroupDN, "member", testAliceDN)
	checkValues(t, b, "uid=dave,"+linkTeamDN, "manager")
	checkValues(t, b, linkTeamDN, "seeAlso", linkTeamDN)
}

// RFC 4519, 3.5: a groupOfNames has a member. The user learns only the names that a
// search would show.
func TestOnlyMemberStays(t *testing.T) {
	const open, hidden = "cn=open,ou=groups," + testBaseDN, "cn=hidden,ou=groups," + testBaseDN
	b := newLinkedDirectory(t,
		acl.NewACL(hidden, testAliceDN, acl.All).WithDeny(true),
		acl.NewACL(testBaseDN, testAliceDN, acl.Delete|acl.Search|acl.Read))
	testutil.NoError(t, b.Add(newGroup(open, linkMemberDN)))
	testutil.NoError(t, b.Add(newGroup(hidden, linkMemberDN)))
	alice := b.As(testAliceDN)
	checkUnchanged(t, b, func() {
		err := alice.Delete(linkMemberDN)
		checkError(t, "delete", err, ErrLinkRequired)
		if err != nil && (!strings.Contains(err.Error(), open) || strings.Contains(err.Error(), hidden)) {
			t.Errorf("error = %q, want only the name %s", err, open)
		}
	})

	// Each update sees the result of the one before it.
	transaction := &Transaction{}
	for _, dn := range []string{open, hidden, linkMemberDN} {
		testutil.NoError(t, b.As(testRootDN).Within(transaction).Delete(dn))
	}
	testutil.NoError(t, transaction.Commit(t.Context()))
	checkValues(t, b, linkGroupDN, "member", testAliceDN)
}

// The right to delete an entry is enough to remove the links to it, but gives no
// other right on the entries with the links.
func TestDeleteNeedsNoRightOnTheLinks(t *testing.T) {
	b := newLinkedDirectory(t, acl.NewACL(linkMemberDN, testAliceDN, acl.Delete))
	alice := b.As(testAliceDN)
	checkUnchanged(t, b, func() {
		checkRefused(t, "change of the group", alice.Modify(linkGroupDN, []Modification{change(ModDelete, "member", linkMemberDN)}))
	})
	testutil.NoError(t, alice.Delete(linkMemberDN))
	checkValues(t, b, linkGroupDN, "member", testAliceDN)
}
