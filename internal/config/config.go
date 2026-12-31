// Package config names the fixed paths and users on the server. Berth has no
// config file: its two settings are kept in the state.
package config

// Fixed paths and names on the server.
const (
	// ProjectsDir holds one folder per deployment, named after its hostname.
	ProjectsDir = "/srv/berth"
	KnownHosts  = "/etc/berth/known_hosts"
	StateDir    = "/var/lib/berth"
	Socket      = "/run/berth/berth.sock"
	Binary      = "/usr/local/bin/berth"
	// SSHHostKey is the server's own public host key. A workflow that
	// deploys is given it, so that it talks to this server only.
	SSHHostKey = "/etc/ssh/ssh_host_ed25519_key.pub"
	// GitUser fetches code and owns the checkouts.
	GitUser = "berth-git"
	// McpUser runs the MCP server when an agent connects over SSH. Its home
	// and the list of keys that may connect belong to root, so the user
	// cannot change them.
	McpUser           = "berth-mcp"
	McpHome           = "/var/lib/berth/mcp-home"
	McpAuthorizedKeys = McpHome + "/.ssh/authorized_keys"
	// DeployUser is who a remote-deploy key logs in as, for example from a
	// GitHub workflow. Each key in its list starts the deploy of one
	// deployment. Home and list belong to root, as for McpUser.
	DeployUser           = "berth-deploy"
	DeployHome           = "/var/lib/berth/deploy-home"
	DeployAuthorizedKeys = DeployHome + "/.ssh/authorized_keys"
	// Group is the group of the worker's socket. McpUser and DeployUser are
	// its members, so that they can connect.
	Group = "berth"
)
