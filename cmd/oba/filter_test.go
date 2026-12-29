package main

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/testutil/bertest"
)

// composed encodes AND, OR or NOT with the filters inside.
func composed(tag int, filters ...[]byte) []byte {
	e := bertest.NewEncoder(64)
	e.WriteTaggedValue(tag, true, slices.Concat(filters...))
	return e.Bytes()
}

type substring struct {
	tag  int
	text string
}

func substrings(attribute string, parts ...substring) []byte {
	contents := bertest.NewEncoder(64)
	contents.WriteOctetString([]byte(attribute))
	pos := contents.BeginSequence()
	for _, part := range parts {
		contents.WriteTaggedValue(part.tag, false, []byte(part.text))
	}
	contents.EndSequence(pos)
	return composed(ldap.FilterTagSubstrings, contents.Bytes())
}

func present(attribute string) []byte {
	e := bertest.NewEncoder(64)
	e.WriteTaggedValue(ldap.FilterTagPresent, false, []byte(attribute))
	return e.Bytes()
}

func extensible(parts ...substring) []byte {
	contents := bertest.NewEncoder(64)
	for _, part := range parts {
		contents.WriteTaggedValue(part.tag, false, []byte(part.text))
	}
	return composed(ldap.FilterTagExtensibleMatch, contents.Bytes())
}

// RFC 4511, 4.5.1.7.7: a value and a type or a rule, in the order of their tags.
func TestExtensibleFiltersOverLDAP(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	rule := func(text string) substring { return substring{ldap.ExtMatchMatchingRule, text} }
	attribute := func(text string) substring { return substring{ldap.ExtMatchType, text} }
	value := func(text string) substring { return substring{ldap.ExtMatchMatchValue, text} }
	inName := func(text string) substring { return substring{ldap.ExtMatchDNAttributes, text} }

	for name, tt := range map[string]struct {
		filter []byte
		code   ldap.ResultCode
		want   []string
	}{
		"type":                 {extensible(attribute("uid"), value("ALICE")), ldap.ResultSuccess, []string{aliceDN}},
		"type and rule":        {extensible(rule("caseExactMatch"), attribute("uid"), value("alice")), ldap.ResultSuccess, []string{aliceDN}},
		"another case":         {extensible(rule("caseExactMatch"), attribute("uid"), value("ALICE")), ldap.ResultSuccess, nil},
		"only a rule":          {extensible(rule("2.5.13.5"), value("alice")), ldap.ResultSuccess, []string{aliceDN}},
		"name of the entry":    {extensible(attribute("ou"), value("users"), inName("\xff")), ldap.ResultSuccess, []string{usersDN, aliceDN, bobDN}},
		"without the name":     {extensible(attribute("ou"), value("users"), inName("\x00")), ldap.ResultSuccess, []string{usersDN}},
		"unknown rule":         {composed(ldap.FilterTagNot, extensible(rule("1.2.3"), attribute("uid"), value("alice"))), ldap.ResultSuccess, nil},
		"password":             {extensible(rule("octetStringMatch"), attribute("userPassword"), value(userSecret)), ldap.ResultSuccess, nil},
		"no type and no rule":  {extensible(value("alice")), ldap.ResultProtocolError, nil},
		"no value":             {extensible(rule("caseExactMatch"), attribute("uid")), ldap.ResultProtocolError, nil},
		"wrong order":          {extensible(attribute("uid"), rule("caseExactMatch"), value("alice")), ldap.ResultProtocolError, nil},
		"two values":           {extensible(attribute("uid"), value("alice"), value("bob")), ldap.ResultProtocolError, nil},
		"boolean without byte": {extensible(attribute("uid"), value("alice"), inName("")), ldap.ResultProtocolError, nil},
	} {
		found, code := c.search(searchOptions{filter: tt.filter})
		testutil.Equal(t, name, code, tt.code)
		testutil.Equal(t, name+": entries", len(found), len(tt.want))
		for _, dn := range tt.want {
			testutil.Equal(t, name+" finds "+dn, found[dn].dn, dn)
		}
	}
}

// A filter with only a rule looks at every attribute, so it must not tell a user
// the value of one that the user may not search. Anonymous users may search cn,
// uid and mail.
func TestRuleFilterKeepsHiddenAttributes(t *testing.T) {
	srv := newDirectoryServer(t, exampleRules())
	anonymous, bob := connect(t, srv), connectAs(t, srv, bobDN, userSecret)
	for _, tt := range []struct {
		user  string
		c     *ldapClient
		value string
		want  int
	}{
		{"anonymous", anonymous, "alice", 1},
		{"anonymous", anonymous, "Smith", 0},
		{"bob", bob, "Smith", 2},
	} {
		found, code := tt.c.search(searchOptions{filter: extensible(
			substring{ldap.ExtMatchMatchingRule, "caseExactMatch"}, substring{ldap.ExtMatchMatchValue, tt.value})})
		testutil.Equal(t, tt.user+" searches "+tt.value, code, ldap.ResultSuccess)
		testutil.Equal(t, tt.user+" finds "+tt.value, len(found), tt.want)
	}
}

// RFC 4511, 4.5.1.7 and RFC 4526: which filters are wrong, and which ones find
// nothing because they are undefined.
func TestFiltersOverLDAP(t *testing.T) {
	c := connectAs(t, newDirectoryServer(t, nil), rootDN, rootPW)
	initial := func(text string) substring { return substring{ldap.SubstringInitial, text} }
	middle := func(text string) substring { return substring{ldap.SubstringAny, text} }
	final := func(text string) substring { return substring{ldap.SubstringFinal, text} }
	alice := []string{aliceDN}

	for name, tt := range map[string]struct {
		filter []byte
		code   ldap.ResultCode
		want   []string
	}{
		"all parts":            {substrings("uid", initial("a"), middle("li"), middle("c"), final("e")), ldap.ResultSuccess, alice},
		"no part":              {substrings("uid"), ldap.ResultProtocolError, nil},
		"two initial":          {substrings("uid", initial("a"), initial("l")), ldap.ResultProtocolError, nil},
		"initial after any":    {substrings("uid", middle("l"), initial("a")), ldap.ResultProtocolError, nil},
		"any after final":      {substrings("uid", final("e"), middle("l")), ldap.ResultProtocolError, nil},
		"two final":            {substrings("uid", final("e"), final("e")), ldap.ResultProtocolError, nil},
		"unknown part":         {substrings("uid", substring{3, "a"}), ldap.ResultProtocolError, nil},
		"empty any":            {substrings("uid", initial("a"), middle("")), ldap.ResultSuccess, nil},
		"not of an empty any":  {composed(ldap.FilterTagNot, substrings("uid", middle(""))), ldap.ResultSuccess, nil},
		"not of an empty part": {composed(ldap.FilterTagNot, substrings("uid", initial(""))), ldap.ResultSuccess, nil},
		"not with two filters": {composed(ldap.FilterTagNot, present("cn"), present("sn")), ldap.ResultProtocolError, nil},
		"not without a filter": {composed(ldap.FilterTagNot), ldap.ResultProtocolError, nil},
		"false":                {composed(ldap.FilterTagOr), ldap.ResultSuccess, nil},
		"true": {
			composed(ldap.FilterTagAnd, composed(ldap.FilterTagAnd), substrings("uid", initial("ali"))), ldap.ResultSuccess, alice,
		},
		"not false": {
			composed(ldap.FilterTagAnd, composed(ldap.FilterTagNot, composed(ldap.FilterTagOr)), substrings("uid", initial("ali"))), ldap.ResultSuccess, alice,
		},
		"not of an unknown attribute": {composed(ldap.FilterTagNot, present("shoeSize")), ldap.ResultSuccess, nil},
	} {
		found, code := c.search(searchOptions{filter: tt.filter})
		testutil.Equal(t, name, code, tt.code)
		testutil.Equal(t, name+": entries", len(found), len(tt.want))
		for _, dn := range tt.want {
			testutil.Equal(t, name+" finds "+dn, found[dn].dn, dn)
		}
	}

	all, _ := c.search(searchOptions{})
	found, code := c.search(searchOptions{filter: composed(ldap.FilterTagAnd)})
	testutil.Equal(t, "the true filter", code, ldap.ResultSuccess)
	testutil.Equal(t, "entries of the true filter", len(found), len(all))
}
