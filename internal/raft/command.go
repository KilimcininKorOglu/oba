package raft

// Command types for LDAP operations and cluster config sync.
const (
	CmdPut           uint8 = iota // Add or modify entry
	CmdDelete                     // Delete entry
	CmdModifyDN                   // Rename/move entry
	CmdConfigUpdate               // Config section update
	CmdACLFullUpdate              // Full ACL config update
	CmdACLAddRule                 // Add single ACL rule
	CmdACLUpdateRule              // Update single ACL rule
	CmdACLDeleteRule              // Delete single ACL rule
	CmdACLSetDefault              // Set default ACL policy
)

// Database IDs for multi-database support.
const (
	DBMain uint8 = iota // Main LDAP database
	DBLog               // Log database
)

// ConfigCommand represents a config update command for Raft replication.
type ConfigCommand struct {
	Section string            // Config section: "logging", "server", "security.ratelimit", etc.
	Data    map[string]string // Section data as string key-value pairs
	Version uint64            // Config version for conflict detection
}

// SerializeConfigCommand encodes a ConfigCommand to bytes.
func SerializeConfigCommand(cmd *ConfigCommand) ([]byte, error) {
	var e encoder
	e.string16(cmd.Section)
	e.uint64(cmd.Version)
	e.count16(len(cmd.Data))
	for k, v := range cmd.Data {
		e.string16(k)
		e.string16(v)
	}
	return e.result()
}

// DeserializeConfigCommand decodes a ConfigCommand from bytes.
func DeserializeConfigCommand(data []byte) (*ConfigCommand, error) {
	d := decoder{data: data}
	cmd := &ConfigCommand{
		Section: d.string16(),
		Version: d.uint64(),
		Data:    make(map[string]string),
	}
	for range d.uint16() {
		key := d.string16()
		cmd.Data[key] = d.string16()
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// ACLRuleData represents a single ACL rule for serialization.
type ACLRuleData struct {
	Target     string   // Target DN pattern
	Subject    string   // Subject DN pattern
	Scope      string   // Scope: "base", "one", "subtree"
	Rights     []string // Rights: "read", "write", "add", "delete", "search", "compare", "all"
	Attributes []string // Attribute filter (empty = all)
	Deny       bool     // Deny rule flag
}

// ACLCommand represents an ACL update command for Raft replication.
type ACLCommand struct {
	DefaultPolicy string        // Default policy: "allow" or "deny"
	Rules         []ACLRuleData // Full ruleset (for full update)
	Rule          *ACLRuleData  // Single rule (for add/update)
	RuleIndex     int           // Rule index (for update/delete)
	Version       uint64        // ACL version for conflict detection
}

// SerializeACLCommand encodes an ACLCommand to bytes.
func SerializeACLCommand(cmd *ACLCommand) ([]byte, error) {
	var e encoder
	e.string16(cmd.DefaultPolicy)
	e.uint64(cmd.Version)
	e.index32(cmd.RuleIndex)
	e.count16(len(cmd.Rules))
	for i := range cmd.Rules {
		e.aclRule(&cmd.Rules[i])
	}
	e.bool(cmd.Rule != nil)
	if cmd.Rule != nil {
		e.aclRule(cmd.Rule)
	}
	return e.result()
}

// DeserializeACLCommand decodes an ACLCommand from bytes.
func DeserializeACLCommand(data []byte) (*ACLCommand, error) {
	d := decoder{data: data}
	cmd := &ACLCommand{
		DefaultPolicy: d.string16(),
		Version:       d.uint64(),
		RuleIndex:     d.index32(),
	}
	cmd.Rules = make([]ACLRuleData, d.uint16())
	for i := range cmd.Rules {
		cmd.Rules[i] = d.aclRule()
	}
	if d.bool() {
		rule := d.aclRule()
		cmd.Rule = &rule
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func (e *encoder) aclRule(rule *ACLRuleData) {
	e.string16(rule.Target)
	e.string16(rule.Subject)
	e.string16(rule.Scope)
	e.strings16(rule.Rights)
	e.strings16(rule.Attributes)
	e.bool(rule.Deny)
}

func (d *decoder) aclRule() ACLRuleData {
	return ACLRuleData{
		Target:     d.string16(),
		Subject:    d.string16(),
		Scope:      d.string16(),
		Rights:     d.strings16(),
		Attributes: d.strings16(),
		Deny:       d.bool(),
	}
}

// Command represents an LDAP operation or config/ACL change to be replicated.
type Command struct {
	Type       uint8  // CmdPut, CmdDelete, CmdModifyDN, CmdConfigUpdate, CmdACL*
	DatabaseID uint8  // Target database (DBMain, DBLog)
	DN         string // Target DN
	OldDN      string // Previous DN (for CmdModifyDN)
	EntryDN    string // Entry DN
	EntryData  []byte // Serialized entry data (for CmdPut)
	ConfigData []byte // Serialized ConfigCommand (for CmdConfigUpdate)
	ACLData    []byte // Serialized ACLCommand (for CmdACL*)
}

// Serialize encodes the command to bytes.
func (c *Command) Serialize() ([]byte, error) {
	var e encoder
	e.byte(c.Type)
	e.byte(c.DatabaseID)
	e.string16(c.DN)
	e.string16(c.OldDN)
	e.string16(c.EntryDN)
	e.bytes32(c.EntryData)
	e.bytes32(c.ConfigData)
	e.bytes32(c.ACLData)
	return e.result()
}

// DeserializeCommand decodes a command from bytes.
func DeserializeCommand(data []byte) (*Command, error) {
	d := decoder{data: data}
	cmd := &Command{
		Type:       d.byte(),
		DatabaseID: d.byte(),
		DN:         d.string16(),
		OldDN:      d.string16(),
		EntryDN:    d.string16(),
		EntryData:  d.bytes32(),
	}
	// The old format ends before these two fields.
	if d.more() {
		cmd.ConfigData = d.bytes32()
	}
	if d.more() {
		cmd.ACLData = d.bytes32()
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// CreateConfigUpdateCommand creates a Raft command for config update.
func CreateConfigUpdateCommand(section string, data map[string]string, version uint64) (*Command, error) {
	configData, err := SerializeConfigCommand(&ConfigCommand{
		Section: section,
		Data:    data,
		Version: version,
	})
	if err != nil {
		return nil, err
	}

	return &Command{
		Type:       CmdConfigUpdate,
		ConfigData: configData,
	}, nil
}

// newACLCommand creates a Raft command of cmdType with the encoded aclCmd.
func newACLCommand(cmdType uint8, aclCmd *ACLCommand) (*Command, error) {
	aclData, err := SerializeACLCommand(aclCmd)
	if err != nil {
		return nil, err
	}
	return &Command{Type: cmdType, ACLData: aclData}, nil
}

// CreateACLFullUpdateCommand creates a Raft command for full ACL update.
func CreateACLFullUpdateCommand(rules []ACLRuleData, defaultPolicy string, version uint64) (*Command, error) {
	return newACLCommand(CmdACLFullUpdate, &ACLCommand{
		DefaultPolicy: defaultPolicy,
		Rules:         rules,
		Version:       version,
	})
}

// CreateACLAddRuleCommand creates a Raft command for adding an ACL rule.
func CreateACLAddRuleCommand(rule *ACLRuleData, index int, version uint64) (*Command, error) {
	return newACLCommand(CmdACLAddRule, &ACLCommand{Rule: rule, RuleIndex: index, Version: version})
}

// CreateACLUpdateRuleCommand creates a Raft command for updating an ACL rule.
func CreateACLUpdateRuleCommand(rule *ACLRuleData, index int, version uint64) (*Command, error) {
	return newACLCommand(CmdACLUpdateRule, &ACLCommand{Rule: rule, RuleIndex: index, Version: version})
}

// CreateACLDeleteRuleCommand creates a Raft command for deleting an ACL rule.
func CreateACLDeleteRuleCommand(index int, version uint64) (*Command, error) {
	return newACLCommand(CmdACLDeleteRule, &ACLCommand{RuleIndex: index, Version: version})
}

// CreateACLSetDefaultCommand creates a Raft command for setting default ACL policy.
func CreateACLSetDefaultCommand(defaultPolicy string, version uint64) (*Command, error) {
	return newACLCommand(CmdACLSetDefault, &ACLCommand{DefaultPolicy: defaultPolicy, Version: version})
}
