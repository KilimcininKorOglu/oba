package backend

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

var (
	// ErrReferral is returned when another server holds the entry. A ReferralError
	// names the server.
	ErrReferral = errors.New("backend: another server holds the entry")
	// ErrMultipleServers is returned for a move into or out of a subtree of another
	// server.
	ErrMultipleServers = errors.New("backend: another server holds a part of the tree")
)

const refAttribute = "ref"

// ReferralError tells which server holds an entry.
type ReferralError struct {
	at     schema.Key // The referral entry
	refs   []string   // Its values
	target schema.DN
	below  int // How many levels the target is below the referral entry
}

func (e *ReferralError) Error() string { return ErrReferral.Error() + ": " + e.target.String() }

// Unwrap returns ErrReferral.
func (e *ReferralError) Unwrap() error { return ErrReferral }

// URIs returns the URIs of the entry on the other servers. Scope is base, one or
// sub for a search and "" for every other operation (RFC 3296, 5.2 to 5.4).
func (e *ReferralError) URIs(scope string) []string {
	uris := make([]string, len(e.refs))
	for i, ref := range e.refs {
		uris[i] = e.uri(ref, scope)
	}
	return uris
}

func (e *ReferralError) uri(ref, scope string) string {
	uri := referenceURI(ref)
	to, err := parseLDAPURL(uri)
	if err != nil {
		return uri
	}
	dn := e.target.String()
	switch {
	case to.dn != "" && e.below == 0:
		dn = to.dn
	case to.dn != "":
		dn = e.target.Lowest(e.below).String() + "," + to.dn
	}
	result := to.server + "/" + escapeURL(dn)
	if scope != "" {
		result += "??" + scope
	}
	if to.extensions != "" {
		result += strings.Repeat("?", 4-strings.Count(result, "?")) + to.extensions
	}
	return result
}

// referenceURI returns the URI in a value of ref. A label can follow it after a
// space (RFC 2079).
func referenceURI(ref string) string {
	uri, _, _ := strings.Cut(strings.TrimSpace(ref), " ")
	return uri
}

// ldapURL holds the parts of an LDAP URL (RFC 4516) that a referral keeps.
type ldapURL struct {
	server     string // With the scheme
	dn         string // Decoded
	extensions string // As written
}

var errNoLDAPURL = errors.New("no LDAP URL")

func parseLDAPURL(uri string) (ldapURL, error) {
	parsed, err := url.Parse(uri)
	if err != nil {
		return ldapURL{}, err
	}
	if parsed.Scheme != "ldap" && parsed.Scheme != "ldaps" {
		return ldapURL{}, errNoLDAPURL
	}
	if !strings.HasPrefix(uri[len(parsed.Scheme):], "://") || parsed.User != nil || parsed.Fragment != "" {
		return ldapURL{}, errors.New("wrong LDAP URL")
	}
	result := ldapURL{server: parsed.Scheme + "://" + parsed.Host, dn: strings.TrimPrefix(parsed.Path, "/")}
	// The attributes, the scope, the filter and the extensions
	if parts := strings.SplitN(parsed.RawQuery, "?", 4); len(parts) == 4 {
		result.extensions = parts[3]
	}
	return result, nil
}

// escapeURL encodes each byte that an LDAP URL cannot hold within its DN (RFC
// 4516, 2.1).
func escapeURL(text string) string {
	const plain = "-._~:/@!$&'()*+,;="
	var escaped strings.Builder
	for _, c := range []byte(text) {
		if '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || strings.IndexByte(plain, c) >= 0 {
			escaped.WriteByte(c)
		} else {
			fmt.Fprintf(&escaped, "%%%02X", c)
		}
	}
	return escaped.String()
}

// checkReferences refuses values of ref that no client could follow.
func checkReferences(entry *Entry) error {
	for _, ref := range entry.GetAttribute(refAttribute) {
		uri := referenceURI(ref)
		_, err := parseLDAPURL(uri)
		if errors.Is(err, errNoLDAPURL) {
			if scheme, _, found := strings.Cut(uri, ":"); found && scheme != "" {
				continue
			}
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidValue, refAttribute, err)
		}
	}
	return nil
}

// WithReferrals returns a session that gives a referral for the entries of other
// servers. Every other session treats the referral entries as normal ones.
func (s *Session) WithReferrals() *Session {
	referring := *s
	referring.refer = true
	return &referring
}

// topReferral returns the highest referral entry at or above the key, or nil.
func (b *ObaBackend) topReferral(txn any, key schema.Key) (*storage.Entry, error) {
	var top *storage.Entry
	for ; key != ""; key = key.Parent() {
		entry, err := b.getStoredIn(txn, key)
		if errors.Is(err, ErrEntryNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if b.attributeTypes().IsReferral(entry.Attributes) {
			top = entry
		}
	}
	return top, nil
}

// isElsewhere tells if the key is at or below a referral entry.
func (b *ObaBackend) isElsewhere(key schema.Key) (elsewhere bool, err error) {
	err = b.view(func(txn any) error {
		top, err := b.topReferral(txn, key)
		elsewhere = top != nil
		return err
	})
	return elsewhere, err
}

// isHiddenPart tells if the session must not show the entry, because another
// server holds it. After a failed read it hides the entry.
func (s *Session) isHiddenPart(key schema.Key) bool {
	if !s.refer {
		return false
	}
	elsewhere, err := s.backend.isElsewhere(key)
	return elsewhere || err != nil
}

// locate returns an error when another server holds the entry: a ReferralError, or
// ErrEntryNotFound for a user who may not know the other server.
func (s *Session) locate(txn any, name schema.DN) error {
	if !s.refer {
		return nil
	}
	top, err := s.backend.topReferral(txn, name.Key())
	if err != nil || top == nil {
		return err
	}
	if !s.canRefer(top) {
		return ErrEntryNotFound
	}
	return referTo(top, name)
}

// locateDN is locate for a DN of a request. An invalid one is no error here,
// because the operation itself refuses it.
func (s *Session) locateDN(dn string) error {
	name, err := s.backend.entryName(dn)
	if err != nil || !s.refer {
		return nil
	}
	return s.backend.view(func(txn any) error { return s.locate(txn, name) })
}

func (s *Session) canRefer(referral *storage.Entry) bool {
	access := s.access(referral.Key)
	return len(referral.Attributes[refAttribute]) > 0 && access.Allows(acl.Search) &&
		access.AllowsAttribute(acl.Read, s.backend.ruleNames(refAttribute)...)
}

func referTo(referral *storage.Entry, target schema.DN) *ReferralError {
	return &ReferralError{
		at:     referral.Key,
		refs:   toStrings(referral.Attributes[refAttribute]),
		target: target,
		below:  target.Depth() - len(referral.Key.Names()),
	}
}

// checkReferral tells the leader if the request belongs to another server. A user
// who may not know that server first needs the rights for the operation.
func (s *Session) checkReferral(r *request) error {
	located := s.locateDN(r.target())
	if errors.Is(located, ErrReferral) {
		return located
	}
	if err := s.permit(r); err != nil {
		return err
	}
	if located != nil || !s.refer || r.Action != moveAction {
		return located
	}
	to, err := s.backend.MovedDN(r.Move)
	if err != nil {
		return err
	}
	located = s.locateDN(to)
	if errors.Is(located, ErrReferral) {
		return ErrMultipleServers
	}
	return located
}

// target returns the DN of the entry that a client wants to change.
func (r *request) target() string {
	switch {
	case r.Entry != nil:
		return r.Entry.DN
	case r.Move != nil:
		return r.Move.DN
	}
	return r.DN
}

// cutReferrals takes the subtrees of other servers out of a region.
func (s *Session) cutReferrals(ctx context.Context, txn any, limit timeLimit, found *regions, in region) error {
	wanted := filter.NewEqualityFilter(attrObjectClass, []byte(schema.ReferralClass))
	return s.backend.scanIn(txn, in.base, in.scope, wanted, func(stored *storage.Entry) error {
		if s.backend.attributeTypes().IsReferral(stored.Attributes) {
			found.cut[stored.Key] = stored
		}
		return limit.check(ctx)
	})
}

// isCut tells if another server holds the entry with the key.
func (r *regions) isCut(key schema.Key) bool {
	for ; len(r.cut) > 0 && key != ""; key = key.Parent() {
		if r.cut[key] != nil {
			return true
		}
	}
	return false
}

// references returns the subtrees of other servers that the user may know.
func (s *Session) references(found *regions, scope storage.Scope) ([]*ReferralError, error) {
	var references []*ReferralError
	for key, referral := range found.cut {
		if found.isCut(key.Parent()) || !s.canRefer(referral) {
			continue
		}
		name, err := s.backend.ParseDN(referral.DN)
		if err != nil {
			return nil, err
		}
		references = append(references, referTo(referral, name))
	}
	for _, target := range found.targets {
		// The reference for a whole subtree covers the target in it.
		if scope != storage.ScopeSubtree || found.cut[target.at] == nil {
			references = append(references, target)
		}
	}
	return references, nil
}

// giveReferences calls refer once for each subtree of another server. RFC 4511,
// 4.5.3: the scope is base in a search of one level.
func (s *Session) giveReferences(found *regions, scope storage.Scope, refer func(uris []string)) error {
	if refer == nil {
		return nil
	}
	references, err := s.references(found, scope)
	if err != nil {
		return err
	}
	word := "sub"
	if scope == storage.ScopeOneLevel {
		word = "base"
	}
	given := make(map[string]bool)
	for _, reference := range references {
		uris := reference.URIs(word)
		if key := strings.Join(uris, " "); !given[key] {
			given[key] = true
			refer(uris)
		}
	}
	return nil
}
