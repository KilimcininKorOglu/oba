// Package peer connects the servers of a cluster.
//
// Each connection is TLS 1.3 with a certificate on both sides. The certificate
// names the cluster and the server. A connection serves one purpose, so a large
// entry or a whole database does not hold up the signs of the leader:
//
//   - votes and signs of the consensus
//   - log entries of the consensus
//   - the whole data for a member that is far behind
//   - requests that a server hands to the leader
//
// Each side sends an empty frame when it is silent, so both notice within seconds
// that the network between them is cut.
package peer
