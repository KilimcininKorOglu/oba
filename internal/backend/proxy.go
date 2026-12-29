package backend

import "errors"

// ErrMayNotActAs is returned when a user may not work in the name of another one. It
// does not tell if that user exists.
var ErrMayNotActAs = errors.New("backend: the user may not work in the name of the other one")

// ActAs returns the DN of the account dn when the user of the session may work in
// its name. That needs a rule with the proxy right on the entry of the account. The
// root account needs no rule, and nobody else can work in its name.
func (s *Session) ActAs(dn string) (string, error) {
	name, err := s.backend.entryName(dn)
	if err != nil || s.closed || s.user == "" {
		return "", ErrMayNotActAs
	}
	key := name.Key()
	if key == s.user {
		return s.bindDN, nil
	}
	if s.backend.isRootKey(key) || (!s.root && !s.access(key).AllowsProxy()) {
		return "", ErrMayNotActAs
	}
	account, err := s.backend.Account(dn)
	for _, closed := range []error{ErrEntryNotFound, ErrAccountDisabled, ErrAccountLocked} {
		if errors.Is(err, closed) {
			return "", ErrMayNotActAs
		}
	}
	return account, err
}
