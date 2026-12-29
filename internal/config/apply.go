package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// yamlSetter stores the value of a YAML node in the config.
type yamlSetter func(node *yamlNode) error

// applyFields calls the setter of each child node. Unknown keys are ignored.
func applyFields(node *yamlNode, fields map[string]yamlSetter) error {
	for _, child := range node.children {
		set, ok := fields[child.key]
		if !ok {
			continue
		}
		if err := set(child); err != nil {
			return err
		}
	}
	return nil
}

// section returns a setter that applies a nested node to target.
func section[T any](apply func(*yamlNode, *T) error, target *T) yamlSetter {
	return func(node *yamlNode) error { return apply(node, target) }
}

// parsed returns a setter that keeps the current value of target when the node
// has no value.
func parsed[T any](target *T, parse func(string) (T, error)) yamlSetter {
	return func(node *yamlNode) error {
		if node.value == "" {
			return nil
		}
		value, err := parse(node.value)
		if err != nil {
			return err
		}
		*target = value
		return nil
	}
}

func setString(target *string) yamlSetter {
	return parsed(target, func(s string) (string, error) { return s, nil })
}

func setInt(target *int) yamlSetter {
	return parsed(target, func(s string) (int, error) {
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, ErrInvalidNumber
		}
		return n, nil
	})
}

func setUint(target *uint64) yamlSetter {
	return parsed(target, func(s string) (uint64, error) {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, ErrInvalidNumber
		}
		return n, nil
	})
}

func setDuration(target *time.Duration) yamlSetter {
	return parsed(target, parseDuration)
}

func setBool(target *bool) yamlSetter {
	return func(node *yamlNode) error {
		*target = parseBool(node.value)
		return nil
	}
}

// setList accepts an inline array or list items.
func setList(target *[]string) yamlSetter {
	return func(node *yamlNode) error {
		if items := parseInlineArray(node.value); items != nil {
			*target = items
		} else if len(node.listItems) > 0 {
			*target = node.listItems
		}
		return nil
	}
}

// applyConfig applies parsed YAML nodes to the config struct.
func applyConfig(root *yamlNode, config *Config) error {
	return applyFields(root, map[string]yamlSetter{
		"server":    section(applyServerConfig, &config.Server),
		"directory": section(applyDirectoryConfig, &config.Directory),
		"storage":   section(applyStorageConfig, &config.Storage),
		"logging":   section(applyLogConfig, &config.Logging),
		"security":  section(applySecurityConfig, &config.Security),
		"acl":       section(applyACLConfig, &config.ACL),
		"aclFile":   setString(&config.ACLFile),
		"rest":      section(applyRESTConfig, &config.REST),
		"cluster":   section(applyClusterConfig, &config.Cluster),
	})
}

func applyServerConfig(node *yamlNode, config *ServerConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"address":        setString(&config.Address),
		"tlsAddress":     setString(&config.TLSAddress),
		"tlsCert":        setString(&config.TLSCert),
		"tlsKey":         setString(&config.TLSKey),
		"tlsClientCA":    setString(&config.TLSClientCA),
		"maxConnections": setInt(&config.MaxConnections),
		"readTimeout":    setDuration(&config.ReadTimeout),
		"writeTimeout":   setDuration(&config.WriteTimeout),
		"pidFile":        setString(&config.PIDFile),
	})
}

func applyDirectoryConfig(node *yamlNode, config *DirectoryConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"baseDN":       setString(&config.BaseDN),
		"rootDN":       setString(&config.RootDN),
		"rootPassword": setString(&config.RootPassword),
		"schemaFile":   setString(&config.SchemaFile),
	})
}

func applyStorageConfig(node *yamlNode, config *StorageConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"dataDir":            setString(&config.DataDir),
		"walDir":             setString(&config.WALDir),
		"pageSize":           setInt(&config.PageSize),
		"bufferPoolSize":     setString(&config.BufferPoolSize),
		"checkpointInterval": setDuration(&config.CheckpointInterval),
		"cacheSize":          setInt(&config.CacheSize),
	})
}

func applyLogConfig(node *yamlNode, config *LogConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"level":  setString(&config.Level),
		"format": setString(&config.Format),
		"output": setString(&config.Output),
		"store":  section(applyLogStoreConfig, &config.Store),
	})
}

func applyLogStoreConfig(node *yamlNode, config *LogStoreConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled":    setBool(&config.Enabled),
		"dbPath":     setString(&config.DBPath),
		"maxEntries": setInt(&config.MaxEntries),
		"maxAge":     setDuration(&config.MaxAge),
		"archiveDir": setString(&config.ArchiveDir),
		"compress":   setBool(&config.Compress),
		"retainDays": setInt(&config.RetainDays),
	})
}

func applySecurityConfig(node *yamlNode, config *SecurityConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"allowPlaintextBind": setStrictBool(&config.AllowPlaintextBind),
		"passwordPolicy":     section(applyPasswordPolicyConfig, &config.PasswordPolicy),
		"rateLimit":          section(applyRateLimitConfig, &config.RateLimit),
		"encryption":         section(applyEncryptionConfig, &config.Encryption),
	})
}

// ApplyEnvironment replaces the settings that lookup has a value for.
func (c *SecurityConfig) ApplyEnvironment(lookup func(name string) string) error {
	const name = "OBA_SECURITY_ALLOW_PLAINTEXT_BIND"
	node := &yamlNode{key: "allowPlaintextBind", value: lookup(name)}
	if node.value == "" {
		return nil
	}
	if err := applySecurityConfig(&yamlNode{children: []*yamlNode{node}}, c); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func applyPasswordPolicyConfig(node *yamlNode, config *PasswordPolicyConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled":          setBool(&config.Enabled),
		"minLength":        setInt(&config.MinLength),
		"requireUppercase": setBool(&config.RequireUppercase),
		"requireLowercase": setBool(&config.RequireLowercase),
		"requireDigit":     setBool(&config.RequireDigit),
		"requireSpecial":   setBool(&config.RequireSpecial),
		"maxAge":           setDuration(&config.MaxAge),
		"historyCount":     setInt(&config.HistoryCount),
	})
}

func applyRateLimitConfig(node *yamlNode, config *RateLimitConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled":         setBool(&config.Enabled),
		"maxAttempts":     setInt(&config.MaxAttempts),
		"lockoutDuration": setDuration(&config.LockoutDuration),
	})
}

func applyEncryptionConfig(node *yamlNode, config *EncryptionConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled": setBool(&config.Enabled),
		"keyFile": setString(&config.KeyFile),
	})
}

func applyACLConfig(node *yamlNode, config *ACLConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"defaultPolicy": setString(&config.DefaultPolicy),
		"rules":         section(applyACLRules, &config.Rules),
	})
}

// setStrictBool refuses an unknown value. It is for a setting whose wrong value
// causes damage: a deny rule that is read as false allows what its author wanted
// to forbid, and a server that does not know its cluster starts one of its own.
func setStrictBool(target *bool) yamlSetter {
	return parsed(target, func(s string) (bool, error) {
		switch strings.ToLower(s) {
		case "true", "yes", "on", "1":
			return true, nil
		case "false", "no", "off", "0":
			return false, nil
		}
		return false, fmt.Errorf("%w: %s", ErrInvalidBool, s)
	})
}

func applyACLRules(node *yamlNode, rules *[]ACLRuleConfig) error {
	*rules = nil
	for _, child := range node.children {
		var rule ACLRuleConfig
		err := applyFields(child, map[string]yamlSetter{
			"target":     setString(&rule.Target),
			"subject":    setString(&rule.Subject),
			"scope":      setString(&rule.Scope),
			"rights":     setList(&rule.Rights),
			"attributes": setList(&rule.Attributes),
			"deny":       setStrictBool(&rule.Deny),
		})
		if err != nil {
			return err
		}
		*rules = append(*rules, rule)
	}
	return nil
}

func applyRESTConfig(node *yamlNode, config *RESTConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled":     setBool(&config.Enabled),
		"address":     setString(&config.Address),
		"tlsAddress":  setString(&config.TLSAddress),
		"jwtSecret":   setString(&config.JWTSecret),
		"tokenTTL":    setDuration(&config.TokenTTL),
		"rateLimit":   setInt(&config.RateLimit),
		"corsOrigins": setList(&config.CORSOrigins),
	})
}

func applyClusterConfig(node *yamlNode, config *ClusterConfig) error {
	return applyFields(node, map[string]yamlSetter{
		"enabled":          setStrictBool(&config.Enabled),
		"listen":           setString(&config.Listen),
		"address":          setString(&config.Address),
		"caCert":           setString(&config.CACert),
		"cert":             setString(&config.Cert),
		"key":              setString(&config.Key),
		"join":             setStrictBool(&config.Join),
		"peers":            section(applyClusterPeers, &config.Peers),
		"snapshotInterval": setUint(&config.SnapshotInterval),
	})
}

// clusterVariables are the environment variables of the cluster section with the
// keys that they replace.
var clusterVariables = map[string]string{
	"OBA_CLUSTER_ENABLED":           "enabled",
	"OBA_CLUSTER_LISTEN":            "listen",
	"OBA_CLUSTER_ADDRESS":           "address",
	"OBA_CLUSTER_CA_CERT":           "caCert",
	"OBA_CLUSTER_CERT":              "cert",
	"OBA_CLUSTER_KEY":               "key",
	"OBA_CLUSTER_JOIN":              "join",
	"OBA_CLUSTER_PEERS":             "peers",
	"OBA_CLUSTER_SNAPSHOT_INTERVAL": "snapshotInterval",
}

// ApplyEnvironment replaces the settings that lookup has a value for, such as
// OBA_CLUSTER_ADDRESS. OBA_CLUSTER_PEERS has the form "1=node1:4445,2=node2:4445".
func (c *ClusterConfig) ApplyEnvironment(lookup func(name string) string) error {
	for name, key := range clusterVariables {
		value := lookup(name)
		if value == "" {
			continue
		}
		node := &yamlNode{key: key, value: value}
		if key == "peers" {
			node = peersNode(value)
		}
		if err := applyClusterConfig(&yamlNode{children: []*yamlNode{node}}, c); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func peersNode(text string) *yamlNode {
	node := &yamlNode{key: "peers"}
	for peer := range strings.SplitSeq(text, ",") {
		id, addr, _ := strings.Cut(strings.TrimSpace(peer), "=")
		node.children = append(node.children, &yamlNode{children: []*yamlNode{{key: "id", value: id}, {key: "addr", value: addr}}})
	}
	return node
}

// setPeerID refuses an empty ID, because a peer has no default ID.
func setPeerID(target *uint64) yamlSetter {
	set := setUint(target)
	return func(node *yamlNode) error {
		if node.value == "" {
			return ErrInvalidNumber
		}
		return set(node)
	}
}

func applyClusterPeers(node *yamlNode, peers *[]PeerConfig) error {
	*peers = nil
	for _, child := range node.children {
		var peer PeerConfig
		err := applyFields(child, map[string]yamlSetter{
			"id":   setPeerID(&peer.ID),
			"addr": setString(&peer.Addr),
		})
		if err != nil {
			return err
		}
		if peer.ID > 0 || peer.Addr != "" {
			*peers = append(*peers, peer)
		}
	}
	return nil
}
