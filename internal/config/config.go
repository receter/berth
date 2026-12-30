// Package config names the fixed paths and users on the server. Berth has no
// config file: its one setting, the default domain, is kept in the state.
package config

// Fixed paths and names on the server.
const (
	// ProjectsDir holds one folder per deployment, named after its hostname.
	ProjectsDir = "/srv/berth"
	KnownHosts  = "/etc/berth/known_hosts"
	StateDir    = "/var/lib/berth"
	Socket      = "/run/berth/berth.sock"
	Binary      = "/usr/local/bin/berth"
	// GitUser fetches code and owns the checkouts.
	GitUser = "berth-git"
	// McpUser runs the MCP server when an agent connects over SSH. Its home
	// and the list of keys that may connect belong to root, so the user
	// cannot change them.
	McpUser           = "berth-mcp"
	McpHome           = "/var/lib/berth/mcp-home"
	McpAuthorizedKeys = McpHome + "/.ssh/authorized_keys"
)
