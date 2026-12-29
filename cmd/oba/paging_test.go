package main

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// Tests of RFC 2696. The rules that it leaves to the server are in
// docs/ldap-design.md, "Paged Results".

const pagedResults = "1.2.840.113556.1.4.319"

func pageControl(size int64, cookie []byte) ldap.Control {
	e := bertest.NewEncoder(64)
	pos := e.BeginSequence()
	e.WriteInteger(size)
	e.WriteOctetString(cookie)
	e.EndSequence(pos)
	return ldap.Control{OID: pagedResults, Criticality: true, Value: e.Bytes()}
}

// searchAnswer holds the messages of a search.
type searchAnswer struct {
	dns      []string
	entries  []foundEntry
	code     ldap.ResultCode
	controls []ldap.Control
	// references holds the URIs of each reference, separated by spaces.
	references []string
}

func (c *ldapClient) searchWith(options searchOptions, controls ...ldap.Control) searchAnswer {
	c.t.Helper()
	c.send(ldap.ApplicationSearchRequest, options.encode(), controls...)
	var answer searchAnswer
	for {
		message := c.receive()
		if message.Operation.Tag == ldap.ApplicationSearchResultDone {
			answer.code, answer.controls = resultCode(c.t, message), message.Controls
			return answer
		}
		if message.Operation.Tag == ldap.ApplicationSearchResultReference {
			answer.references = append(answer.references, readURIs(c.t, message.Operation.Data))
			continue
		}
		entry := parseEntry(c.t, message)
		answer.dns, answer.entries = append(answer.dns, entry.dn), append(answer.entries, entry)
	}
}

type pageAnswer struct {
	searchAnswer

	size   int64
	cookie []byte
}

// page asks for a page and reads the control of the response.
func (c *ldapClient) page(options searchOptions, size int64, cookie []byte) pageAnswer {
	c.t.Helper()
	page := pageAnswer{searchAnswer: c.searchWith(options, pageControl(size, cookie))}
	for _, control := range page.controls {
		testutil.Equal(c.t, "response control", control.OID, pagedResults)
		value := testutil.Must(ber.NewBERDecoder(control.Value).ReadSequenceContents())(c.t)
		page.size = testutil.Must(value.ReadInteger())(c.t)
		page.cookie = testutil.Must(value.ReadOctetString())(c.t)
	}
	return page
}

// expectPage checks a page and returns its cookie.
func (c *ldapClient) expectPage(what string, got pageAnswer, entries int, more bool) []byte {
	c.t.Helper()
	testutil.Equal(c.t, what+": result", got.code, ldap.ResultSuccess)
	testutil.Equal(c.t, what+": entries", len(got.dns), entries)
	testutil.Equal(c.t, what+": controls", len(got.controls), 1)
	testutil.Equal(c.t, what+": more", len(got.cookie) > 0, more)
	return got.cookie
}

// RFC 2696, 3 and 4: the pages hold every entry once, the response names the size
// of the result, and the last cookie is empty.
func TestPagesHoldEveryEntryOnce(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	c := connectAs(t, srv, rootDN, rootPW)
	all := c.searchWith(searchOptions{})
	testutil.Equal(t, "entries without pages", len(all.dns), 5)

	for size, want := range map[int64][]int{1: {1, 1, 1, 1, 1}, 2: {2, 2, 1}, 3: {3, 2}, 5: {5}, 9: {5}, 0: {5}} {
		var found []string
		var cookie []byte
		for i, entries := range want {
			page := c.page(searchOptions{}, size, cookie)
			cookie = c.expectPage("page", page, entries, i < len(want)-1)
			testutil.Equal(t, "size of the result", page.size, 5)
			found = append(found, page.dns...)
		}
		if !slices.Equal(found, all.dns) {
			t.Errorf("pages of %d hold %v, want %v", size, found, all.dns)
		}
	}
}

// RFC 2696, 3: only the page size may change between the requests.
func TestPageSizeCanChange(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	cookie := c.expectPage("first", c.page(searchOptions{}, 1, nil), 1, true)
	c.expectPage("rest", c.page(searchOptions{}, 100, cookie), 4, false)
}

// A cookie works only for its own search, once and on its own connection.
func TestForeignCookies(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	refuse := func(what string, c *ldapClient, options searchOptions, cookie []byte) {
		t.Helper()
		page := c.page(options, 2, cookie)
		testutil.Equal(t, what+": result", page.code, ldap.ResultUnwillingToPerform)
		testutil.Equal(t, what+": entries", len(page.dns), 0)
	}
	c := connectAs(t, srv, rootDN, rootPW)
	begin := func() []byte { return c.expectPage("first", c.page(searchOptions{}, 2, nil), 2, true) }

	refuse("invented cookie", c, searchOptions{}, []byte("0"))
	refuse("other connection", connectAs(t, srv, rootDN, rootPW), searchOptions{}, begin())
	for what, other := range map[string]searchOptions{
		"other base":       {base: "ou=users,dc=example,dc=com"},
		"other scope":      {baseOnly: true},
		"other filter":     {equal: [2]string{"uid", "bob"}},
		"other attributes": {attributes: []string{"mail"}},
		"other types only": {typesOnly: true},
	} {
		cookie := begin()
		refuse(what, c, other, cookie)
		refuse(what+", then the right one", c, searchOptions{}, cookie)
	}

	used := begin()
	c.expectPage("second", c.page(searchOptions{}, 2, used), 2, true)
	refuse("used cookie", c, searchOptions{}, used)

	// The login of another user ends the search of the last one.
	cookie := begin()
	testutil.Equal(t, "login of alice", c.bind(aliceDN, userSecret), ldap.ResultSuccess)
	refuse("other user", c, searchOptions{}, cookie)
}

// RFC 2696, 3: the size 0 with the last cookie ends the search.
func TestEndOfAPagedSearch(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	cookie := c.expectPage("first", c.page(searchOptions{}, 2, nil), 2, true)
	c.expectPage("end", c.page(searchOptions{}, 0, cookie), 0, false)
	testutil.Equal(t, "page after the end", c.page(searchOptions{}, 2, cookie).code, ldap.ResultUnwillingToPerform)
}

// RFC 2696, 3: a server with a limit on open searches ages out the oldest, and
// then answers unwillingToPerform.
func TestOldestPagedSearchEnds(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	var cookies [][]byte
	for range 9 {
		cookies = append(cookies, c.expectPage("first", c.page(searchOptions{}, 2, nil), 2, true))
	}
	testutil.Equal(t, "oldest", c.page(searchOptions{}, 2, cookies[0]).code, ldap.ResultUnwillingToPerform)
	for _, cookie := range cookies[1:] {
		c.expectPage("open search", c.page(searchOptions{}, 9, cookie), 3, false)
	}
}

// The size limit holds for the whole search (RFC 4511, 4.5.1.4), and a page that
// is not smaller changes nothing (RFC 2696, 3).
func TestSizeLimitOverPages(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	limited := searchOptions{sizeLimit: 3}
	cookie := c.expectPage("first", c.page(limited, 2, nil), 2, true)
	last := c.page(limited, 2, cookie)
	testutil.Equal(t, "last page: result", last.code, ldap.ResultSizeLimitExceeded)
	testutil.Equal(t, "last page: entries", len(last.dns), 1)
	testutil.Equal(t, "last page: cookie", len(last.cookie), 0)

	for _, size := range []int64{3, 4} {
		page := c.page(limited, size, nil)
		testutil.Equal(t, "large page: result", page.code, ldap.ResultSizeLimitExceeded)
		testutil.Equal(t, "large page: entries", len(page.dns), 3)
		testutil.Equal(t, "large page: controls", len(page.controls), 0)
	}
}

// A page shows what the user may read at its time. RFC 2696, 6: the size tells
// nothing about hidden entries.
func TestPagesFollowTheDirectory(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	root := connectAs(t, srv, rootDN, rootPW)
	anonymous := connect(t, srv)
	page := anonymous.page(searchOptions{filter: present("mail"), base: "ou=users,dc=example,dc=com"}, 5, nil)
	anonymous.expectPage("search of an anonymous user", page, 2, false)
	page = anonymous.page(searchOptions{filter: present("sn"), base: "ou=users,dc=example,dc=com"}, 5, nil)
	anonymous.expectPage("search in a hidden attribute", page, 0, false)
	testutil.Equal(t, "size without hidden entries", page.size, 0)

	people := searchOptions{filter: present("mail")}
	first := root.page(people, 1, nil)
	cookie := root.expectPage("first", first, 1, true)
	rest := aliceDN
	if first.dns[0] == aliceDN {
		rest = bobDN
	}
	testutil.Equal(t, "delete the next entry", root.delete(rest), ldap.ResultSuccess)
	testutil.Equal(t, "add a new entry", root.add(carolDN, userAttributes("carol")), ldap.ResultSuccess)
	root.expectPage("page of a deleted entry", root.page(people, 5, cookie), 0, false)
}

// An account that was closed between two pages sees nothing more.
func TestPagesOfAClosedAccount(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	alice := connectAs(t, srv, aliceDN, userSecret)
	cookie := alice.expectPage("first", alice.page(searchOptions{}, 1, nil), 1, true)
	testutil.Equal(t, "delete alice", connectAs(t, srv, rootDN, rootPW).delete(aliceDN), ldap.ResultSuccess)
	alice.send(ldap.ApplicationSearchRequest, searchOptions{}.encode(), pageControl(5, cookie))
	alice.receiveNotice(ldap.ResultStrongerAuthRequired)
}

// RFC 2696, 2: the value is a sequence of a size from 0 on and a cookie.
func TestInvalidPageControls(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	size := bertest.NewEncoder(8)
	pos := size.BeginSequence()
	size.WriteInteger(3)
	size.EndSequence(pos)
	for what, value := range map[string][]byte{
		"no value":      nil,
		"negative size": pageControl(-1, nil).Value,
		"too large":     pageControl(1<<31, nil).Value,
		"no cookie":     size.Bytes(),
		"no sequence":   {0x02, 0x01, 0x03},
	} {
		answer := c.searchWith(searchOptions{}, ldap.Control{OID: pagedResults, Value: value})
		testutil.Equal(t, what+": result", answer.code, ldap.ResultProtocolError)
		testutil.Equal(t, what+": entries", len(answer.dns), 0)
	}
}

// Searches that fail or find nothing need no second page.
func TestPagesWithoutEntries(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	c.expectPage("nothing found", c.page(searchOptions{equal: [2]string{"uid", "nobody"}}, 2, nil), 0, false)
	c.expectPage("root DSE", c.page(searchOptions{rootDSE: true}, 2, nil), 1, false)
	missing := c.page(searchOptions{base: "ou=missing,dc=example,dc=com"}, 2, nil)
	testutil.Equal(t, "missing base", missing.code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "critical page of a persistent search",
		c.searchWith(searchOptions{}, persistentSearch(), pageControl(2, nil)).code, ldap.ResultUnavailableCriticalExtension)
}
