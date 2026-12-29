package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

func (h *ldapHandlers) add(_ *server.Connection, req *ldap.AddRequest) *server.OperationResult {
	return h.change(req.Options, req)
}

func (h *ldapHandlers) delete(_ *server.Connection, req *ldap.DeleteRequest) *server.OperationResult {
	return h.change(req.Options, req)
}

func (h *ldapHandlers) modify(_ *server.Connection, req *ldap.ModifyRequest) *server.OperationResult {
	return h.change(req.Options, req)
}

func (h *ldapHandlers) modifyDN(_ *server.Connection, req *ldap.ModifyDNRequest) *server.OperationResult {
	return h.change(req.Options, req)
}

func (h *ldapHandlers) change(options ldap.Options, request any) *server.OperationResult {
	session := sessionOf(h.backend, options)
	return h.changeResult(session, options, request, makeChange(session, request))
}

// makeChange makes the change of a request, or adds it to the transaction of the
// session.
func makeChange(session *backend.Session, request any) error {
	switch req := request.(type) {
	case *ldap.AddRequest:
		return session.Add(newEntry(req))
	case *ldap.DeleteRequest:
		return session.Delete(req.DN)
	case *ldap.ModifyRequest:
		return session.Modify(req.Object, modifications(req))
	case *ldap.ModifyDNRequest:
		return session.ModifyDN(&backend.ModifyDNRequest{
			DN:           req.Entry,
			NewRDN:       req.NewRDN,
			DeleteOldRDN: req.DeleteOldRDN,
			NewSuperior:  req.NewSuperior,
		})
	}
	return fmt.Errorf("unknown change %T", request)
}

func newEntry(req *ldap.AddRequest) *backend.Entry {
	entry := backend.NewEntry(req.Entry)
	for _, attr := range req.Attributes {
		for _, value := range toStrings(attr.Values) {
			entry.AddAttributeValue(attr.Type, value)
		}
	}
	return entry
}

func modifications(req *ldap.ModifyRequest) []backend.Modification {
	changes := make([]backend.Modification, len(req.Changes))
	for i, change := range req.Changes {
		changes[i] = backend.Modification{
			Type:      backend.ModificationType(change.Operation),
			Attribute: change.Attribute.Type,
			Values:    toStrings(change.Attribute.Values),
		}
	}
	return changes
}

// changedEntry returns the DN that is missing when the change gives noSuchObject.
func changedEntry(request any, err error) string {
	switch req := request.(type) {
	case *ldap.AddRequest:
		return req.Entry
	case *ldap.DeleteRequest:
		return req.DN
	case *ldap.ModifyRequest:
		return req.Object
	case *ldap.ModifyDNRequest:
		if errors.Is(err, backend.ErrNewSuperiorNotFound) {
			return req.NewSuperior
		}
		return req.Entry
	case *server.PasswordModifyRequest:
		return string(req.UserIdentity)
	}
	return ""
}

// changeResult is resultFor with the copies of the entry that the client asked for.
func (h *ldapHandlers) changeResult(session *backend.Session, options ldap.Options, request any, err error) *server.OperationResult {
	result, copies := resultFor(session, changedEntry(request, err), err), session.Copies()
	if copies.Before != nil && options.PreRead != nil {
		result.PreRead = searchEntry(copies.Before, h.backend.Select(*options.PreRead...), false)
	}
	if copies.After != nil && options.PostRead != nil {
		result.PostRead = searchEntry(copies.After, h.backend.Select(*options.PostRead...), false)
	}
	return result
}

// changePassword serves the Password Modify operation (RFC 3062).
func (h *ldapHandlers) changePassword(conn *server.Connection, req *server.ExtendedRequest) (*server.ExtendedResponse, error) {
	if !conn.IsTLS() {
		return server.RefuseExtended(ldap.ResultConfidentialityRequired, "a password change needs a TLS connection"), nil
	}
	change, err := server.ParsePasswordModifyRequest(req.Value)
	if err != nil {
		return server.RefuseExtended(ldap.ResultProtocolError, "invalid password modify request"), nil
	}
	if req.User == "" && (change.UserIdentity == nil || change.OldPassword == nil) {
		return server.RefuseExtended(ldap.ResultUnwillingToPerform, "a password change needs a login, or the user and the old password"), nil
	}
	generated, err := h.newPassword(req.User, change)
	if err != nil {
		return &server.ExtendedResponse{Result: *operationResult(err)}, nil
	}
	response := &server.ExtendedResponse{Result: *operationResult(nil)}
	if generated != "" {
		response.Value, err = server.EncodeGeneratedPassword(generated)
	}
	return response, err
}

// newPassword changes a password. Without a login the old password proves who the
// client is, so a user with an expired one can still change it.
func (h *ldapHandlers) newPassword(user string, change *server.PasswordModifyRequest) (generated string, err error) {
	if user == "" {
		return h.backend.ChangePasswordOf(string(change.UserIdentity), string(change.OldPassword), optional(change.NewPassword))
	}
	return setPassword(sessionOf(h.backend, ldap.Options{User: user}), user, change)
}

// refusePasswordChange returns the reason why a transaction cannot change a password
// on the connection, or nil. The operation does not protect the passwords by itself,
// so it needs TLS.
func refusePasswordChange(conn *server.Connection, user string) *server.OperationResult {
	switch {
	case !conn.IsTLS():
		return &server.OperationResult{ResultCode: ldap.ResultConfidentialityRequired, DiagnosticMessage: "a password change needs a TLS connection"}
	case user == "":
		return &server.OperationResult{ResultCode: ldap.ResultUnwillingToPerform, DiagnosticMessage: "a password change needs a login"}
	}
	return nil
}

func setPassword(session *backend.Session, user string, change *server.PasswordModifyRequest) (generated string, err error) {
	dn := user
	if change.UserIdentity != nil {
		dn = string(change.UserIdentity)
	}
	return session.ChangePassword(dn, optional(change.OldPassword), optional(change.NewPassword))
}

// optional returns the text of a field, or nil for one that the client did not
// send.
func optional(field []byte) *string {
	if field == nil {
		return nil
	}
	text := string(field)
	return &text
}

// updateOptions returns the options of a request in a transaction.
func updateOptions(request any) ldap.Options {
	switch req := request.(type) {
	case *ldap.AddRequest:
		return req.Options
	case *ldap.DeleteRequest:
		return req.Options
	case *ldap.ModifyRequest:
		return req.Options
	case *ldap.ModifyDNRequest:
		return req.Options
	}
	return ldap.Options{}
}

// commit makes all updates of a transaction or none (RFC 5805).
func (h *ldapHandlers) commit(conn *server.Connection, user string, updates []server.Update) *server.TransactionResult {
	transaction := &backend.Transaction{}
	sessions := make([]*backend.Session, len(updates))
	for i, update := range updates {
		options := updateOptions(update.Request)
		options.User = user
		sessions[i] = sessionOf(h.backend, options).Within(transaction)
		if refused := collect(conn, user, sessions[i], update.Request); refused != nil {
			return &server.TransactionResult{OperationResult: *refused, Failed: update.MessageID}
		}
	}

	err := transaction.Commit(context.Background())
	if failed, ok := errors.AsType[*replica.StepError](err); ok {
		update := updates[failed.Step]
		return &server.TransactionResult{
			OperationResult: *resultFor(sessions[failed.Step], changedEntry(update.Request, err), err),
			Failed:          update.MessageID,
		}
	}
	result := &server.TransactionResult{OperationResult: *operationResult(err)}
	if err != nil {
		return result
	}
	for i, update := range updates {
		result.Updates = append(result.Updates, h.changeResult(sessions[i], updateOptions(update.Request), update.Request, nil))
	}
	return result
}

// collect adds an update to the transaction of the session, or tells why it cannot
// be part of one.
func collect(conn *server.Connection, user string, session *backend.Session, request any) *server.OperationResult {
	var err error
	change, isPassword := request.(*server.PasswordModifyRequest)
	if !isPassword {
		err = makeChange(session, request)
	} else {
		if refused := refusePasswordChange(conn, user); refused != nil {
			return refused
		}
		if change.NewPassword == nil {
			return &server.OperationResult{ResultCode: ldap.ResultUnwillingToPerform, DiagnosticMessage: "a transaction cannot return a generated password"}
		}
		_, err = setPassword(session, user, change)
	}
	if err != nil {
		return operationResult(err)
	}
	return nil
}
