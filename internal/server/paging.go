package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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

// pagedSearch is a search whose client has not read all pages.
type pagedSearch struct {
	cookie  string
	request requestKey
	pages   Pages
}

// pagedSearches holds the open paged searches of a connection, the oldest first.
// So a cookie is worth nothing on another connection. Only the worker uses it.
type pagedSearches struct {
	open []pagedSearch
}

// add keeps a search and returns the cookie for its next page.
func (p *pagedSearches) add(request requestKey, pages Pages) []byte {
	if len(p.open) == maxPagedSearches {
		p.open = slices.Delete(p.open, 0, 1)
	}
	cookie := rand.Text()
	p.open = append(p.open, pagedSearch{cookie: cookie, request: request, pages: pages})
	return []byte(cookie)
}

// take removes the search with this cookie and returns it. Each cookie is good
// for one request. It returns false when there is none, and when the request is
// not the one that began the search.
func (p *pagedSearches) take(cookie []byte, request requestKey) (Pages, bool) {
	i := slices.IndexFunc(p.open, func(s pagedSearch) bool { return s.cookie == string(cookie) })
	if i < 0 {
		return nil, false
	}
	found := p.open[i]
	p.open = slices.Delete(p.open, i, i+1)
	return found.pages, found.request == request
}

// searchPage answers a search with one page of its result.
func (c *Connection) searchPage(msg *request, req *ldap.SearchRequest, page *PagedResultsControl) *SearchResult {
	key := requestKey(sha256.Sum256(msg.Operation.Data))
	if len(page.Cookie) == 0 {
		if req.SizeLimit > 0 && int64(page.Size) >= int64(req.SizeLimit) {
			return c.handler.HandleSearch(msg.ctx, c, req) // One page holds it all (RFC 2696, 3).
		}
		req.Paged = true
		result := c.handler.HandleSearch(msg.ctx, c, req)
		if result.Pages != nil {
			return c.nextPage(msg, key, result.Pages, page.Size)
		}
		if result.ResultCode == ldap.ResultSuccess { // It has no more than one page.
			result.addControl(PagedResultsOID, &PagedResultsControl{Size: estimate(len(result.Entries))})
		}
		return result
	}

	pages, open := c.paged.take(page.Cookie, key)
	switch {
	case !open:
		return refuseSearch(ldap.ResultUnwillingToPerform, "the paged search is not open")
	case page.Size == 0: // The client wants no more pages.
		result := &SearchResult{}
		result.addControl(PagedResultsOID, &PagedResultsControl{})
		return result
	}
	return c.nextPage(msg, key, pages, page.Size)
}

// nextPage reads a page. A first request with the size 0 names no size, so it
// gets everything.
func (c *Connection) nextPage(msg *request, key requestKey, pages Pages, size int32) *SearchResult {
	if size == 0 {
		size = math.MaxInt32
	}
	result, more := pages.Next(msg.ctx, int(size))
	response := &PagedResultsControl{Size: estimate(pages.Size())}
	if more && msg.ctx.Err() == nil {
		response.Cookie = c.paged.add(key, pages)
	}
	result.addControl(PagedResultsOID, response)
	return result
}

func estimate(entries int) int32 { return int32(min(entries, math.MaxInt32)) } // #nosec G115 -- min keeps it in the range
