// Package server provides the LDAP server implementation.
package server

import (
	"sort"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
)

// RootDSE represents the Root DSA-Specific Entry that provides information
// about the server's capabilities. This includes supported controls,
// extended operations, LDAP versions, and naming contexts.
//
// The Root DSE is accessed by searching with:
// - Base DN: "" (empty string)
// - Scope: base
// - Filter: (objectClass=*)
type RootDSE struct {
	// NamingContexts contains the base DNs served by this server.
	NamingContexts []string

	// SupportedLDAPVersion contains the LDAP protocol versions supported.
	SupportedLDAPVersion []string

	// SupportedControl contains the OIDs of supported LDAP controls.
	SupportedControl []string

	// SupportedExtension contains the OIDs of supported extended operations.
	SupportedExtension []string

	// SupportedFeatures contains the OIDs of supported LDAP features.
	SupportedFeatures []string

	// VendorName is the name of the LDAP server vendor.
	VendorName string

	// VendorVersion is the version of the LDAP server.
	VendorVersion string
}

// RootDSEConfig holds configuration for the Root DSE.
type RootDSEConfig struct {
	// NamingContexts contains the base DNs served by this server.
	NamingContexts []string

	// VendorName is the name of the LDAP server vendor.
	VendorName string

	// VendorVersion is the version of the LDAP server.
	VendorVersion string

	// ExtendedDispatcher provides the list of supported extended operations.
	ExtendedDispatcher *ExtendedDispatcher

	// SupportedControls contains the OIDs of supported LDAP controls.
	SupportedControls []string

	// SupportedFeatures contains the OIDs of supported LDAP features.
	SupportedFeatures []string

	// SubschemaSubentry is the DN of the entry that holds the schema.
	SubschemaSubentry string
}

// DefaultVendorName is the default vendor name for the Oba LDAP server.
const DefaultVendorName = "Oba"

// DefaultVendorVersion is the default vendor version (can be overridden at build time).
const DefaultVendorVersion = "dev"

// NewRootDSEConfig creates a new RootDSEConfig with default settings.
func NewRootDSEConfig() *RootDSEConfig {
	return &RootDSEConfig{
		NamingContexts: []string{},
		VendorName:     DefaultVendorName,
		VendorVersion:  DefaultVendorVersion,
	}
}

// WithNamingContexts sets the naming contexts (base DNs).
func (c *RootDSEConfig) WithNamingContexts(contexts ...string) *RootDSEConfig {
	c.NamingContexts = contexts
	return c
}

// WithVendorName sets the vendor name.
func (c *RootDSEConfig) WithVendorName(name string) *RootDSEConfig {
	c.VendorName = name
	return c
}

// WithVendorVersion sets the vendor version.
func (c *RootDSEConfig) WithVendorVersion(version string) *RootDSEConfig {
	c.VendorVersion = version
	return c
}

// WithExtendedDispatcher sets the extended dispatcher for supported extensions.
func (c *RootDSEConfig) WithExtendedDispatcher(dispatcher *ExtendedDispatcher) *RootDSEConfig {
	c.ExtendedDispatcher = dispatcher
	return c
}

// WithSupportedControls sets the supported control OIDs.
func (c *RootDSEConfig) WithSupportedControls(controls ...string) *RootDSEConfig {
	c.SupportedControls = controls
	return c
}

// WithSupportedFeatures sets the supported feature OIDs.
func (c *RootDSEConfig) WithSupportedFeatures(features ...string) *RootDSEConfig {
	c.SupportedFeatures = features
	return c
}

// WithSubschemaSubentry sets the DN of the entry that holds the schema.
func (c *RootDSEConfig) WithSubschemaSubentry(dn string) *RootDSEConfig {
	c.SubschemaSubentry = dn
	return c
}

// RootDSEProvider generates the Root DSE entry based on configuration.
type RootDSEProvider struct {
	config *RootDSEConfig
}

// NewRootDSEProvider creates a new RootDSEProvider with the given configuration.
func NewRootDSEProvider(config *RootDSEConfig) *RootDSEProvider {
	if config == nil {
		config = NewRootDSEConfig()
	}
	return &RootDSEProvider{
		config: config,
	}
}

// GetRootDSE returns the Root DSE entry.
func (p *RootDSEProvider) GetRootDSE() *RootDSE {
	dse := &RootDSE{
		NamingContexts:       make([]string, len(p.config.NamingContexts)),
		SupportedLDAPVersion: []string{"3"},
		VendorName:           p.config.VendorName,
		VendorVersion:        p.config.VendorVersion,
	}

	// Copy naming contexts
	copy(dse.NamingContexts, p.config.NamingContexts)

	// Every connection handles Cancel itself, the others come from the dispatcher.
	dse.SupportedExtension = []string{CancelOID}
	if p.config.ExtendedDispatcher != nil {
		dse.SupportedExtension = append(dse.SupportedExtension, p.config.ExtendedDispatcher.SupportedOIDs()...)
		sort.Strings(dse.SupportedExtension)
	}

	// Copy supported controls
	if len(p.config.SupportedControls) > 0 {
		dse.SupportedControl = make([]string, len(p.config.SupportedControls))
		copy(dse.SupportedControl, p.config.SupportedControls)
		sort.Strings(dse.SupportedControl)
	}

	// Copy supported features
	if len(p.config.SupportedFeatures) > 0 {
		dse.SupportedFeatures = make([]string, len(p.config.SupportedFeatures))
		copy(dse.SupportedFeatures, p.config.SupportedFeatures)
		sort.Strings(dse.SupportedFeatures)
	}

	return dse
}

// GetSearchEntry returns the Root DSE as a SearchEntry for search responses. The
// SASL mechanisms are those that the connection of the client can use now.
func (p *RootDSEProvider) GetSearchEntry(saslMechanisms ...string) *SearchEntry {
	dse := p.GetRootDSE()

	entry := &SearchEntry{Attributes: []ldap.Attribute{}}
	// add leaves out an attribute without values, because LDAP has none.
	add := func(name string, texts ...string) {
		values := make([][]byte, 0, len(texts))
		for _, text := range texts {
			if text != "" {
				values = append(values, []byte(text))
			}
		}
		if len(values) > 0 {
			entry.Attributes = append(entry.Attributes, ldap.Attribute{Type: name, Values: values})
		}
	}

	add("objectClass", "top")
	add("namingContexts", dse.NamingContexts...)
	add("supportedLDAPVersion", dse.SupportedLDAPVersion...)
	add("supportedExtension", dse.SupportedExtension...)
	add("supportedControl", dse.SupportedControl...)
	add("supportedFeatures", dse.SupportedFeatures...)
	add("supportedSASLMechanisms", saslMechanisms...)
	add("subschemaSubentry", p.config.SubschemaSubentry)
	add("vendorName", dse.VendorName)
	add("vendorVersion", dse.VendorVersion)
	return entry
}

// IsRootDSESearch tells if the search is for the root DSE. Only a search of the
// root itself is; a search below the root does not include it (RFC 4512, 5.1).
func IsRootDSESearch(req *ldap.SearchRequest) bool {
	return req.BaseObject == "" && req.Scope == ldap.ScopeBaseObject
}
