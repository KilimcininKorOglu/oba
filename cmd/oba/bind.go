package main

import (
	"bytes"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// The SASL mechanisms of the server.
const (
	saslExternal = "EXTERNAL" // RFC 4422, A
	saslPlain    = "PLAIN"    // RFC 4616
)

// errSubject is returned for a certificate whose subject is no DN.
var errSubject = errors.New("the subject of the certificate is no DN")

// bind serves the Bind operation (RFC 4511, 4.2; RFC 4513).
func (h *ldapHandlers) bind(conn *server.Connection, req *ldap.BindRequest) *server.BindResult {
	if req.Version != server.LDAPVersion3 {
		return server.RefuseBind(ldap.ResultProtocolError, "only LDAP version 3 is supported")
	}
	if req.AuthMethod == ldap.AuthMethodSASL {
		return h.bindSASL(conn, req.SASLCredentials)
	}
	if refusal := refuseSimpleBind(req, h.allowPlaintextBind || conn.IsTLS()); refusal != nil {
		return refusal
	}
	if req.IsAnonymous() {
		return &server.BindResult{OperationResult: *operationResult(nil)}
	}
	return h.login(req.Name, string(req.SimplePassword))
}

// refuseSimpleBind returns the reason why a simple bind request cannot be a login
// at all, or nil. Such a request is no failed login of the account that it names.
// A password needs a confidential connection.
func refuseSimpleBind(req *ldap.BindRequest, confidential bool) *server.BindResult {
	switch {
	case len(req.SimplePassword) > 0 && !confidential:
		return server.RefuseBind(ldap.ResultConfidentialityRequired, "a login with a password needs a TLS connection")
	case req.Name != "" && len(req.SimplePassword) == 0:
		// RFC 4513, 5.1.2: a client could take the success for a login.
		return server.RefuseBind(ldap.ResultUnwillingToPerform, "a login needs a password")
	case req.Name == "" && len(req.SimplePassword) > 0:
		return server.RefuseBind(ldap.ResultInvalidCredentials, "a login needs a name")
	}
	return nil
}

// login checks a password. Neither the name nor the password may be empty.
func (h *ldapHandlers) login(name, password string) *server.BindResult {
	if h.backend.IsAccountLocked(name) {
		return refuseLogin(name, "account is locked due to too many failed attempts")
	}
	err := h.backend.Bind(name, password)
	if errors.Is(err, backend.ErrPasswordExpired) {
		return refuseLogin(name, "the password has expired") // It is no wrong password.
	}
	if err != nil {
		h.backend.RecordAuthFailure(name)
		return refuseLogin(name, "invalid credentials")
	}
	h.backend.RecordAuthSuccess(name)
	return &server.BindResult{OperationResult: *operationResult(nil), User: name}
}

func refuseLogin(name, message string) *server.BindResult {
	result := server.RefuseBind(ldap.ResultInvalidCredentials, message)
	result.User = name
	return result
}

// saslMechanisms returns the mechanisms that the connection can use now.
func saslMechanisms(conn *server.Connection) []string {
	var mechanisms []string
	if conn.GetClientCertificate() != nil {
		mechanisms = append(mechanisms, saslExternal)
	}
	if conn.IsTLS() {
		mechanisms = append(mechanisms, saslPlain)
	}
	return mechanisms
}

func (h *ldapHandlers) bindSASL(conn *server.Connection, request *ldap.SASLCredentials) *server.BindResult {
	switch request.Mechanism {
	case saslExternal:
		return h.bindExternal(conn.GetClientCertificate(), string(request.Credentials))
	case saslPlain:
		return h.bindPlain(conn.IsTLS(), request.Credentials)
	default:
		return server.RefuseBind(ldap.ResultAuthMethodNotSupported, "the SASL mechanism is not supported")
	}
}

// bindExternal logs in the user whom the certificate names (RFC 4513, 5.2.3). It
// needs no password, so the lock and the count of failed logins stay as they are.
func (h *ldapHandlers) bindExternal(cert *x509.Certificate, authzID string) *server.BindResult {
	if cert == nil {
		return server.RefuseBind(ldap.ResultInappropriateAuthentication, "the connection has no certificate of a client")
	}
	subject, err := subjectDN(cert)
	if err != nil {
		return server.RefuseBind(ldap.ResultInvalidCredentials, err.Error())
	}
	user, err := h.backend.Account(subject)
	if err != nil {
		return refuseLogin(subject, "the certificate names no open account")
	}
	if !h.mayActAs(user, authzID) {
		return refuseLogin(user, "the user may not act as another one")
	}
	return &server.BindResult{OperationResult: *operationResult(nil), User: user}
}

// subjectDN returns the subject of a certificate as a DN (RFC 4514, 2.1). It keeps
// the order and the parts of each name, which pkix.Name does not.
func subjectDN(cert *x509.Certificate) (string, error) {
	var names pkix.RDNSequence
	rest, err := asn1.Unmarshal(cert.RawSubject, &names)
	if err != nil || len(rest) > 0 || len(names) == 0 {
		return "", errSubject
	}
	return names.String(), nil
}

// bindPlain logs in a user with a password (RFC 4616). The message holds the
// authorization identity, the name and the password, with a NUL between them.
func (h *ldapHandlers) bindPlain(confidential bool, message []byte) *server.BindResult {
	if !confidential {
		return server.RefuseBind(ldap.ResultConfidentialityRequired, "a login with a password needs a TLS connection")
	}
	if message == nil { // RFC 4422, 5: the empty challenge asks for the message.
		result := server.RefuseBind(ldap.ResultSASLBindInProgress, "")
		result.SASLCredentials = []byte{}
		return result
	}
	parts := bytes.Split(message, []byte{0})
	if len(parts) != 3 || !utf8.Valid(message) {
		return server.RefuseBind(ldap.ResultInvalidCredentials, "invalid PLAIN message")
	}
	name, password := string(parts[1]), string(parts[2])
	if dn, isDN := cutDNPrefix(name); isDN {
		name = dn
	}
	if name == "" || password == "" {
		return server.RefuseBind(ldap.ResultInvalidCredentials, "a login needs a name and a password")
	}
	if !h.mayActAs(name, string(parts[0])) {
		return refuseLogin(name, "the user may not act as another one")
	}
	return h.login(name, password)
}

// mayActAs tells if the user may have the authorization identity that the client
// asks for (RFC 4513, 5.2.1.8). An empty one asks for the user.
func (h *ldapHandlers) mayActAs(user, authzID string) bool {
	if authzID == "" {
		return true
	}
	dn, isDN := cutDNPrefix(authzID)
	if !isDN {
		return false
	}
	asked, askedErr := h.backend.ParseDN(dn)
	own, ownErr := h.backend.ParseDN(user)
	return askedErr == nil && ownErr == nil && asked.Key() == own.Key()
}

// actAs returns the user whom the identity of a proxied authorization control names
// (RFC 4370, 3). An empty identity is an anonymous user, who has no rights of a
// person, so it needs no rule.
func (h *ldapHandlers) actAs(login, identity string) (string, *server.OperationResult) {
	if identity == "" {
		return "", nil
	}
	dn, isDN := cutDNPrefix(identity)
	if !isDN {
		return "", operationResult(backend.ErrMayNotActAs)
	}
	user, err := h.backend.As(login).ActAs(dn)
	if err != nil {
		return "", operationResult(err)
	}
	return user, nil
}

// cutDNPrefix returns the DN of an identity such as "dn:uid=ann,dc=example".
func cutDNPrefix(identity string) (string, bool) {
	const prefix = "dn:"
	if len(identity) < len(prefix) || !strings.EqualFold(identity[:len(prefix)], prefix) {
		return "", false
	}
	return identity[len(prefix):], true
}
