package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// maxPagedSearches is how many paged searches a connection can have open. One
// more closes the oldest (RFC 2696, 3).
const maxPagedSearches = 8

// Pages gives the result of a search in parts.
type Pages interface {
	// Next returns the next entries, at most size of them. It returns false when
	// the search is over, also because of an error in the result.
	Next(ctx context.Context, size int) (result *SearchResult, more bool)
	// Size returns how many entries the search found.
	Size() int
}

// requestKey tells if two search requests are the same.
type requestKey [sha256.Size]byte

// keyOf returns the key of a request: its operation, its sort keys (RFC 2891, 3)
// and its user, without the message ID and the control with the cookie.
func keyOf(msg *request) requestKey {
	// The length keeps the user apart from the operation, which the client writes.
	user := msg.options.User
	data := slices.Concat(binary.AppendUvarint(nil, uint64(len(user))), []byte(user), msg.Operation.Data)
	for _, control := range msg.Controls {
		if control.OID == SortRequestOID {
			data = append(data, control.Value...)
		}
	}
	return sha256.Sum256(data)
}

// pagedSearch is a search whose client has not read all pages.
type pagedSearch struct {
	cookie  string
	request requestKey
	pages   Pages
	sorted  *SortResult
}

// pagedSearches holds the open paged searches of a connection, the oldest first.
// So a cookie is worth nothing on another connection. Only the worker uses it.
type pagedSearches struct {
	open []pagedSearch
}

// add keeps a search and returns the cookie for its next page.
func (p *pagedSearches) add(search pagedSearch) []byte {
	if len(p.open) == maxPagedSearches {
		p.open = slices.Delete(p.open, 0, 1)
	}
	search.cookie = rand.Text()
	p.open = append(p.open, search)
	return []byte(search.cookie)
}

// take removes the search with this cookie and returns it. Each cookie is good
// for one request. It returns false when there is none, and when the request is
// not the one that began the search.
func (p *pagedSearches) take(cookie []byte, request requestKey) (pagedSearch, bool) {
	i := slices.IndexFunc(p.open, func(s pagedSearch) bool { return s.cookie == string(cookie) })
	if i < 0 {
		return pagedSearch{}, false
	}
	found := p.open[i]
	p.open = slices.Delete(p.open, i, i+1)
	return found, found.request == request
}

// searchPage answers a search with one page of its result.
func (c *Connection) searchPage(msg *request, req *ldap.SearchRequest, page *PagedResultsControl) *SearchResult {
	if len(page.Cookie) == 0 {
		return c.firstPage(msg, req, page.Size)
	}
	search, open := c.paged.take(page.Cookie, keyOf(msg))
	switch {
	case !open:
		return refuseSearch(ldap.ResultUnwillingToPerform, "the paged search is not open")
	case page.Size == 0: // The client wants no more pages.
		result := &SearchResult{}
		result.addControl(PagedResultsOID, &PagedResultsControl{})
		return result
	}
	return c.nextPage(msg, search, page.Size)
}

func (c *Connection) firstPage(msg *request, req *ldap.SearchRequest, size int32) *SearchResult {
	if req.SizeLimit > 0 && int64(size) >= int64(req.SizeLimit) {
		return c.handler.HandleSearch(msg.ctx, c, req) // One page holds it all (RFC 2696, 3).
	}
	req.Paged = true
	result := c.handler.HandleSearch(msg.ctx, c, req)
	if result.Pages != nil {
		page := c.nextPage(msg, pagedSearch{request: keyOf(msg), pages: result.Pages, sorted: result.Sorted}, size)
		page.References = result.References
		return page
	}
	if result.ResultCode == ldap.ResultSuccess { // It has no more than one page.
		result.addControl(PagedResultsOID, &PagedResultsControl{Size: estimate(len(result.Entries))})
	}
	return result
}

// nextPage reads a page. A first request with the size 0 names no size, so it
// gets everything.
func (c *Connection) nextPage(msg *request, search pagedSearch, size int32) *SearchResult {
	if size == 0 {
		size = math.MaxInt32
	}
	result, more := search.pages.Next(msg.ctx, int(size))
	result.Sorted = search.sorted
	response := &PagedResultsControl{Size: estimate(search.pages.Size())}
	if more && msg.ctx.Err() == nil {
		response.Cookie = c.paged.add(search)
	}
	result.addControl(PagedResultsOID, response)
	return result
}

func estimate(entries int) int32 { return int32(min(entries, math.MaxInt32)) } // #nosec G115 -- min keeps it in the range
