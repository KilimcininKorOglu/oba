package backend

import (
	"sync"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const badgeDefinitions = `attributeTypes: ( 1.3.6.1.4.1.99999.1.7 NAME 'badgeNumber' EQUALITY integerMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.27 )
objectClasses: ( 1.3.6.1.4.1.99999.2.7 NAME 'badgeHolder' SUP top AUXILIARY MAY badgeNumber )
`

const (
	badgeDN  = "cn=badges," + testBaseDN
	numberDN = "badgeNumber=7," + testBaseDN
)

func newBadgeDirectory(t *testing.T, numbers ...string) *ObaBackend {
	t.Helper()
	b := newDirectory(t)
	testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(badgeDefinitions)))
	for dn, values := range map[string][]string{badgeDN: numbers, numberDN: {"7"}} {
		entry := NewEntry(dn)
		entry.SetAttribute("objectClass", "device", "badgeHolder")
		entry.SetAttribute("cn", "badges")
		if len(values) > 0 {
			entry.SetAttribute("badgeNumber", values...)
		}
		testutil.NoError(t, b.Add(entry))
	}
	return b
}

// RFC 4525, 2: the increment changes all values of the attribute. RFC 4517, 3.3.16:
// an INTEGER has any size.
func TestIncrementChangesAllValues(t *testing.T) {
	b := newBadgeDirectory(t, "1", "-3", "99999999999999999999")
	root := b.As(testRootDN)
	testutil.NoError(t, root.Modify(badgeDN, []Modification{change(ModIncrement, "badgeNumber", "5")}))
	checkValues(t, b, badgeDN, "badgeNumber", "6", "2", "100000000000000000004")
	testutil.NoError(t, root.Modify(badgeDN, []Modification{
		change(ModIncrement, "badgeNumber", "-10"), change(ModIncrement, "BADGENUMBER", "4"),
	}))
	checkValues(t, b, badgeDN, "badgeNumber", "0", "-4", "99999999999999999998")
}

// RFC 4525, 2 and 3, and RFC 4511, 4.6.
func TestIncrementRefusals(t *testing.T) {
	b := newBadgeDirectory(t, "1")
	empty := "cn=empty," + testBaseDN
	entry := device(empty)
	entry.SetAttribute("objectClass", "device", "badgeHolder")
	testutil.NoError(t, b.Add(entry))
	checkUnchanged(t, b, func() {
		for name, tt := range map[string]struct {
			dn     string
			change Modification
			code   ldap.ResultCode
			cause  string
		}{
			"no attribute":          {empty, change(ModIncrement, "badgeNumber", "1"), ldap.ResultNoSuchAttribute, "badgeNumber"},
			"no numbers":            {testAliceDN, change(ModIncrement, "sn", "1"), ldap.ResultConstraintViolation, "sn"},
			"letters":               {badgeDN, change(ModIncrement, "badgeNumber", "one"), ldap.ResultInvalidAttributeSyntax, "badgeNumber"},
			"number with a plus":    {badgeDN, change(ModIncrement, "badgeNumber", "+1"), ldap.ResultInvalidAttributeSyntax, "badgeNumber"},
			"value of the name":     {numberDN, change(ModIncrement, "badgeNumber", "1"), ldap.ResultNotAllowedOnRDN, ""},
			"operational attribute": {badgeDN, change(ModIncrement, "modifyTimestamp", "1"), ldap.ResultConstraintViolation, "modifyTimestamp"},
			"unknown attribute":     {badgeDN, change(ModIncrement, "badges", "1"), ldap.ResultUndefinedAttributeType, "badges"},
		} {
			checkResult(t, name, b.As(testRootDN).Modify(tt.dn, []Modification{tt.change}), tt.code, tt.cause)
		}
		checkRefused(t, "without the right", b.As(testAliceDN).Modify(badgeDN, []Modification{change(ModIncrement, "badgeNumber", "1")}))
	})
}

// RFC 4525, 1: clients use it to take the next number, so no two may get the same.
func TestConcurrentIncrementsGiveDistinctNumbers(t *testing.T) {
	b := newBadgeDirectory(t, "100")
	const clients = 20
	numbers := make(chan string, clients)
	var running sync.WaitGroup
	for range clients {
		running.Go(func() {
			s := b.As(testRootDN).WithExtras(Extras{After: CopyRequest{Wanted: true, Attributes: []string{"badgeNumber"}}})
			if err := s.Modify(badgeDN, []Modification{change(ModIncrement, "badgeNumber", "1")}); err != nil {
				t.Error(err)
				return
			}
			numbers <- s.Copies().After.GetFirstAttribute("badgeNumber")
		})
	}
	running.Wait()
	close(numbers)
	seen := map[string]bool{}
	for number := range numbers {
		seen[number] = true
	}
	testutil.Equal(t, "distinct numbers", len(seen), clients)
	checkValues(t, b, badgeDN, "badgeNumber", "120")
}
