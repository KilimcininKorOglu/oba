package ldap

// Options change how the server performs an operation. They come from the controls
// of the request and not from the operation.
type Options struct {
	// ManageDSA treats referral entries as normal ones (RFC 3296, 3).
	ManageDSA bool
}
