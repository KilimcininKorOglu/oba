package main

import (
	"slices"
	"strconv"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// Tests of RFC 2891. The rules that it leaves to the server are in
// docs/ldap-design.md, "Sorted Results".

const (
	sortRequest  = "1.2.840.113556.1.4.473"
	sortResponse = "1.2.840.113556.1.4.474"
	ignoreCase   = "caseIgnoreOrderingMatch"
)

type sortKey struct {
	attribute, rule string
	reverse         bool
}

// sortControl returns a control that is not critical.
func sortControl(keys ...sortKey) ldap.Control {
	e := bertest.NewEncoder(64)
	list := e.BeginSequence()
	for _, key := range keys {
		pos := e.BeginSequence()
		e.WriteOctetString([]byte(key.attribute))
		if key.rule != "" {
			e.WriteTaggedValue(0, false, []byte(key.rule))
		}
		if key.reverse {
			e.WriteTaggedValue(1, false, []byte{0xFF})
		}
		e.EndSequence(pos)
	}
	e.EndSequence(list)
	return ldap.Control{OID: sortRequest, Value: e.Bytes()}
}

func critical(control ldap.Control) ldap.Control {
	control.Criticality = true
	return control
}

// checkSortResult checks the response control for sorting. The code -1 stands for
// no control.
func checkSortResult(t *testing.T, what string, answer searchAnswer, code ldap.ResultCode, attribute string) {
	t.Helper()
	got, gotAttribute := ldap.ResultCode(-1), ""
	for _, control := range answer.controls {
		if control.OID != sortResponse {
			continue
		}
		value := testutil.Must(ber.NewBERDecoder(control.Value).ReadSequenceContents())(t)
		got = ldap.ResultCode(testutil.Must(value.ReadEnumerated())(t))
		if value.Remaining() > 0 {
			_, _, name, err := value.ReadTaggedValue()
			testutil.NoError(t, err)
			gotAttribute = string(name)
		}
	}
	testutil.Equal(t, what+": sort result", got, code)
	testutil.Equal(t, what+": attribute with the error", gotAttribute, attribute)
}

var people = searchOptions{base: "ou=users,dc=example,dc=com", equal: [2]string{"objectClass", "inetOrgPerson"}, attributes: []string{"cn"}}

func (a searchAnswer) uids() []string {
	uids := make([]string, len(a.dns))
	for i, dn := range a.dns {
		uids[i] = dn[len("uid=") : len(dn)-len(",ou=users,dc=example,dc=com")]
	}
	return uids
}

// newPeopleServer returns a server with alice and bob, whose surname is Smith and
// who have no uidNumber, and three others.
func newPeopleServer(t *testing.T, rules []config.ACLRuleConfig) *LDAPServer {
	t.Helper()
	srv := newDirectoryServer(t, rules)
	root := connectAs(t, srv, rootDN, rootPW)
	for uid, person := range map[string]struct {
		surnames []string
		number   int
	}{
		"carol": {[]string{"Çelik"}, 9},
		"dave":  {[]string{"zorlu", "Acar"}, 10},
		"erin":  {[]string{"demir"}, 100},
	} {
		code, reason := root.addWithReason("uid="+uid+",ou=users,dc=example,dc=com", map[string][]string{
			"objectClass": {"inetOrgPerson", "posixAccount"}, "uid": {uid}, "cn": {uid}, "sn": person.surnames,
			"uidNumber": {strconv.Itoa(person.number)}, "gidNumber": {"1"}, "homeDirectory": {"/home/" + uid},
		})
		testutil.Equal(t, "add "+uid+" "+reason, code, ldap.ResultSuccess)
	}
	return srv
}

// RFC 2891, 2 and 2.2, and RFC 4517, 4.2.12 and 4.2.20.
func TestSortedResults(t *testing.T) {
	c := connectAs(t, newPeopleServer(t, nil), rootDN, rootPW)
	surname := sortKey{"sn", ignoreCase, false}
	name := sortKey{"uid", ignoreCase, false}
	for what, tt := range map[string]struct {
		keys []sortKey
		want []string
	}{
		// dave has the surnames zorlu and Acar, and the least one counts. Ç has a
		// larger code point than every letter of ASCII.
		"text":               {[]sortKey{surname, name}, []string{"dave", "erin", "alice", "bob", "carol"}},
		"text in reverse":    {[]sortKey{{"sn", ignoreCase, true}, name}, []string{"carol", "alice", "bob", "erin", "dave"}},
		"exact text":         {[]sortKey{{"sn", "caseExactOrderingMatch", false}, name}, []string{"dave", "alice", "bob", "erin", "carol"}},
		"second key":         {[]sortKey{surname, {"uid", ignoreCase, true}}, []string{"dave", "erin", "bob", "alice", "carol"}},
		"numbers":            {[]sortKey{{"uidNumber", "", false}, name}, []string{"carol", "dave", "erin", "alice", "bob"}},
		"numbers in reverse": {[]sortKey{{"uidNumber", "", true}, name}, []string{"alice", "bob", "erin", "dave", "carol"}},
		"other names":        {[]sortKey{{"SURNAME", "2.5.13.3", false}, {"0.9.2342.19200300.100.1.1", ignoreCase, false}}, []string{"dave", "erin", "alice", "bob", "carol"}},
	} {
		answer := c.searchWith(people, critical(sortControl(tt.keys...)))
		testutil.Equal(t, what+": result", answer.code, ldap.ResultSuccess)
		checkSortResult(t, what, answer, ldap.ResultSuccess, "")
		if got := answer.uids(); !slices.Equal(got, tt.want) {
			t.Errorf("%s: order %v, want %v", what, got, tt.want)
		}
	}
}

// RFC 2891, 1.1, 1.2 and 2: the reasons not to sort, with a critical control and
// with another one.
func TestResultsThatCannotBeSorted(t *testing.T) {
	c := connectAs(t, newPeopleServer(t, nil), rootDN, rootPW)
	unsorted := c.searchWith(people).uids()
	many := make([]sortKey, 9)
	for i := range many {
		many[i] = sortKey{"description;x-" + strconv.Itoa(i), ignoreCase, false}
	}
	for what, tt := range map[string]struct {
		keys      []sortKey
		code      ldap.ResultCode
		attribute string
	}{
		"unknown attribute":           {[]sortKey{{"sn", ignoreCase, false}, {"shoeSize", "", false}}, ldap.ResultNoSuchAttribute, "shoeSize"},
		"attribute without a rule":    {[]sortKey{{"sn", "", false}}, ldap.ResultInappropriateMatching, "sn"},
		"unknown rule":                {[]sortKey{{"sn", "alphabeticalMatch", false}}, ldap.ResultInappropriateMatching, "sn"},
		"rule for equality":           {[]sortKey{{"sn", "caseIgnoreMatch", false}}, ldap.ResultInappropriateMatching, "sn"},
		"rule for another syntax":     {[]sortKey{{"sn", "integerOrderingMatch", false}}, ldap.ResultInappropriateMatching, "sn"},
		"the same attribute twice":    {[]sortKey{{"sn", ignoreCase, false}, {"surname", ignoreCase, true}}, ldap.ResultUnwillingToPerform, "surname"},
		"more keys than are possible": {many, ldap.ResultUnwillingToPerform, "description;x-8"},
	} {
		answer := c.searchWith(people, sortControl(tt.keys...))
		testutil.Equal(t, what+": result", answer.code, ldap.ResultSuccess)
		checkSortResult(t, what, answer, tt.code, tt.attribute)
		if got := answer.uids(); !slices.Equal(got, unsorted) {
			t.Errorf("%s: entries %v, want %v", what, got, unsorted)
		}

		answer = c.searchWith(people, critical(sortControl(tt.keys...)))
		testutil.Equal(t, what+", critical: result", answer.code, ldap.ResultUnavailableCriticalExtension)
		testutil.Equal(t, what+", critical: entries", len(answer.dns), 0)
		checkSortResult(t, what+", critical", answer, tt.code, tt.attribute)
	}
}

// RFC 2891, 2: a search that fails or finds nothing has no response control.
func TestSortingWithoutEntries(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	control := sortControl(sortKey{"sn", ignoreCase, false})
	nothing := c.searchWith(searchOptions{equal: [2]string{"uid", "nobody"}}, control)
	testutil.Equal(t, "nothing found", nothing.code, ldap.ResultSuccess)
	checkSortResult(t, "nothing found", nothing, -1, "")
	missing := c.searchWith(searchOptions{base: "ou=missing,dc=example,dc=com"}, control)
	testutil.Equal(t, "missing base", missing.code, ldap.ResultNoSuchObject)
	checkSortResult(t, "missing base", missing, -1, "")
	checkSortResult(t, "root DSE", c.searchWith(searchOptions{rootDSE: true}, control), ldap.ResultSuccess, "")
	testutil.Equal(t, "critical order of a persistent search",
		c.searchWith(searchOptions{}, persistentSearch(), critical(control)).code, ldap.ResultUnavailableCriticalExtension)
}

// RFC 2891, 3: the server sorts the whole result and not each page, answers on
// every page and wants the same keys. The size limit gives the first entries.
func TestSortedPages(t *testing.T) {
	c := connectAs(t, newPeopleServer(t, nil), rootDN, rootPW)
	order := sortControl(sortKey{"sn", ignoreCase, false}, sortKey{"uid", ignoreCase, false})
	var found, cookie []byte
	var uids []string
	for page := range 3 {
		answer := c.searchWith(people, order, pageControl(2, cookie))
		testutil.Equal(t, "page: result", answer.code, ldap.ResultSuccess)
		checkSortResult(t, "page", answer, ldap.ResultSuccess, "")
		cookie = cookieOf(t, answer)
		testutil.Equal(t, "more pages", len(cookie) > 0, page < 2)
		uids = append(uids, answer.uids()...)
		if page == 0 {
			found = cookie
		}
	}
	want := []string{"dave", "erin", "alice", "bob", "carol"}
	if !slices.Equal(uids, want) {
		t.Errorf("pages hold %v, want %v", uids, want)
	}
	testutil.Equal(t, "used cookie", c.searchWith(people, order, pageControl(2, found)).code, ldap.ResultUnwillingToPerform)

	first := cookieOf(t, c.searchWith(people, order, pageControl(2, nil)))
	other := sortControl(sortKey{"uid", ignoreCase, true})
	testutil.Equal(t, "other keys", c.searchWith(people, other, pageControl(2, first)).code, ldap.ResultUnwillingToPerform)
	first = cookieOf(t, c.searchWith(people, order, pageControl(2, nil)))
	testutil.Equal(t, "no keys", c.searchWith(people, pageControl(2, first)).code, ldap.ResultUnwillingToPerform)

	limited := people
	limited.sizeLimit = 2
	answer := c.searchWith(limited, order)
	testutil.Equal(t, "size limit: result", answer.code, ldap.ResultSizeLimitExceeded)
	checkSortResult(t, "size limit", answer, ldap.ResultSuccess, "")
	if got := answer.uids(); !slices.Equal(got, want[:2]) {
		t.Errorf("entries within the size limit %v, want %v", got, want[:2])
	}
}

func cookieOf(t *testing.T, answer searchAnswer) []byte {
	t.Helper()
	i := slices.IndexFunc(answer.controls, func(control ldap.Control) bool { return control.OID == pagedResults })
	if i < 0 {
		t.Fatalf("no page control in the response with the result %s", answer.code)
	}
	value := testutil.Must(ber.NewBERDecoder(answer.controls[i].Value).ReadSequenceContents())(t)
	testutil.Must(value.ReadInteger())(t)
	return testutil.Must(value.ReadOctetString())(t)
}

// The order must not tell the values that the access rules hide.
func TestOrderOfHiddenValues(t *testing.T) {
	c := connectAs(t, newPeopleServer(t, []config.ACLRuleConfig{{
		Target: "dc=example,dc=com", Subject: "authenticated", Rights: []string{"read", "search"},
		Attributes: []string{"objectClass", "uid", "cn"},
	}}), aliceDN, userSecret)
	unsorted := c.searchWith(people).uids()
	testutil.Equal(t, "entries", len(unsorted), 5)
	for _, reverse := range []bool{false, true} {
		for _, key := range []sortKey{{"sn", ignoreCase, reverse}, {"uidNumber", "", reverse}} {
			if got := c.searchWith(people, sortControl(key)).uids(); !slices.Equal(got, unsorted) {
				t.Errorf("order by the hidden attribute %s: %v, want %v", key.attribute, got, unsorted)
			}
		}
	}
}

// RFC 2891, 1.1: the form of the value.
func TestInvalidSortControls(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	key := func(fields func(e *bertest.Encoder)) []byte {
		e := bertest.NewEncoder(32)
		list := e.BeginSequence()
		pos := e.BeginSequence()
		fields(e)
		e.EndSequence(pos)
		e.EndSequence(list)
		return e.Bytes()
	}
	for what, value := range map[string][]byte{
		"no value":     nil,
		"no keys":      sortControl().Value,
		"no attribute": key(func(e *bertest.Encoder) { e.WriteTaggedValue(0, false, []byte(ignoreCase)) }),
		"fields in the wrong order": key(func(e *bertest.Encoder) {
			e.WriteOctetString([]byte("sn"))
			e.WriteTaggedValue(1, false, []byte{0xFF})
			e.WriteTaggedValue(0, false, []byte(ignoreCase))
		}),
		"unknown field": key(func(e *bertest.Encoder) {
			e.WriteOctetString([]byte("sn"))
			e.WriteTaggedValue(2, false, []byte{0xFF})
		}),
		"long boolean": key(func(e *bertest.Encoder) {
			e.WriteOctetString([]byte("sn"))
			e.WriteTaggedValue(1, false, []byte{0xFF, 0xFF})
		}),
	} {
		answer := c.searchWith(searchOptions{}, ldap.Control{OID: sortRequest, Value: value})
		testutil.Equal(t, what+": result", answer.code, ldap.ResultProtocolError)
		testutil.Equal(t, what+": entries", len(answer.dns), 0)
	}
}
