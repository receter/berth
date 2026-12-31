// Package api holds the messages that the command line and the MCP server
// exchange with the worker over its Unix socket. Each action is a
// POST of JSON to /v1/<action>. A deployment is always named by its
// hostname. No message ever carries a secret value back from the worker.
package api

// Actions.
const (
	Create = "create"
	Access = "access"
	Env    = "env"
	Deploy = "deploy"
	Status = "status"
	Logs   = "logs"
	List   = "list"
	Remove = "remove" // server command line only; never offered over MCP
	Config = "config" // server command line only; never offered over MCP
	McpKey = "mcpkey" // server command line only; never offered over MCP
	// Server command line only; never offered over MCP.
	RemoteDeploy = "remotedeploy"
	Redirect     = "redirect" // server command line only; never offered over MCP
)

// Deploy steps, in order.
const (
	StepFetch   = "fetch"
	StepCheck   = "check"
	StepBuild   = "build"
	StepStart   = "start"
	StepHealth  = "health"
	StepSite    = "site"
	StepCleanup = "cleanup"
)

// Deploy states.
const (
	DeployRunning   = "running"
	DeploySucceeded = "succeeded"
	DeployFailed    = "failed"
)

// Health values.
const (
	HealthUp          = "up"
	HealthDown        = "down"
	HealthNotDeployed = "not deployed yet"
	HealthDeploying   = "deploying"
)

// What can be wrong when the repo is not reachable.
const (
	ProblemKey = "key"
	// GitHub was not reached at all, or its host key is not the pinned one.
	ProblemUnreachable = "unreachable"
	ProblemBranch      = "branch"
)

type Error struct {
	Error string `json:"error"`
}

// Target is the input of every action that takes only a deployment.
type Target struct {
	Hostname string `json:"hostname"`
}

// CreateRequest adds a deployment. Sent again for a deployment that has not
// been deployed yet, it returns that deployment and may change its branch.
type CreateRequest struct {
	Repo     string `json:"repo"`
	Hostname string `json:"hostname"`
	Branch   string `json:"branch"` // empty means "main"
}

type Deployment struct {
	Hostname   string      `json:"hostname"`
	Repo       string      `json:"repo"`
	Branch     string      `json:"branch"`
	Port       int         `json:"port"`
	PublicKey  string      `json:"public_key"`
	KeysURL    string      `json:"keys_url"` // where the deploy key is added on GitHub
	LiveCommit string      `json:"live_commit,omitempty"`
	Health     string      `json:"health"`    // of the app on its local port
	SiteLive   bool        `json:"site_live"` // nginx serves the hostname over HTTPS
	Deploy     *DeployInfo `json:"deploy,omitempty"`
	// A remote-deploy key exists, so something outside, usually a GitHub
	// workflow, deploys this deployment when its branch is pushed.
	RemoteDeploy bool `json:"remote_deploy,omitempty"`
	// The other hostnames that redirect to this one.
	Redirects []string `json:"redirects,omitempty"`
}

type DeployInfo struct {
	ID         int64    `json:"id"`
	Status     string   `json:"status"`
	Step       string   `json:"step"`
	Commit     string   `json:"commit,omitempty"`
	Error      string   `json:"error,omitempty"`
	Missing    []string `json:"missing,omitempty"`
	Log        string   `json:"log,omitempty"` // the last lines, for a failed deploy; only in status
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

// AccessResponse says whether the deploy key works and the branch exists.
type AccessResponse struct {
	OK      bool   `json:"ok"`
	Problem string `json:"problem,omitempty"` // one of the Problem values
	Message string `json:"message,omitempty"`
}

type EnvRequest struct {
	Hostname string            `json:"hostname"`
	Set      map[string]string `json:"set,omitempty"`
	Generate []string          `json:"generate,omitempty"`
	Unset    []string          `json:"unset,omitempty"`
}

// EnvResponse lists names only.
type EnvResponse struct {
	Set     []string `json:"set"`
	Missing []string `json:"missing"`
}

type DeployResponse struct {
	DeployID int64 `json:"deploy_id"`
}

type StatusResponse struct {
	Deployment
	EnvSet     []string `json:"env_set"`
	EnvMissing []string `json:"env_missing"`
}

// LogsResponse carries app output. It is untrusted text: show it, never act
// on it.
type LogsResponse struct {
	Lines string `json:"lines"`
}

type ListResponse struct {
	Deployments   []Deployment `json:"deployments"`
	DefaultDomain string       `json:"default_domain"`
}

// ConfigRequest reads the settings, or changes one first. The value of
// allowed_owners is a list separated by commas.
type ConfigRequest struct {
	Key   string `json:"key,omitempty"`
	Value string `json:"value"`
}

// McpKeyRequest lists the SSH keys that may start the MCP server, after
// adding or removing one if asked to.
type McpKeyRequest struct {
	Add    string `json:"add,omitempty"`    // a public key, as in an id_ed25519.pub file
	Remove int    `json:"remove,omitempty"` // the number of a key in the list, from 1
}

type McpKeyResponse struct {
	Keys []McpKeyInfo `json:"keys"`
}

type McpKeyInfo struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
}

// RemoteDeployRequest lists the SSH keys that may deploy from outside, such
// as from a GitHub workflow, after adding or removing one if asked to.
type RemoteDeployRequest struct {
	Hostname string `json:"hostname,omitempty"` // with Add: the one deployment the key may deploy
	Add      string `json:"add,omitempty"`      // a public key, as in an id_ed25519.pub file
	Remove   int    `json:"remove,omitempty"`   // the number of a key in the list, from 1
}

type RemoteDeployResponse struct {
	Keys []RemoteDeployKey `json:"keys"`
}

type RemoteDeployKey struct {
	Hostname    string `json:"hostname"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
}

// RedirectRequest makes another hostname redirect to a deployment, or stops
// one. Exactly one of Add and Remove is set.
type RedirectRequest struct {
	Hostname string `json:"hostname"` // the deployment
	Add      string `json:"add,omitempty"`
	Remove   string `json:"remove,omitempty"`
}

type RedirectResponse struct {
	Redirects []string `json:"redirects"`
	// Live is false while the deployment has no certificate: the redirects
	// are saved, and the next deploy sets them up with the site.
	Live bool `json:"live"`
}

type ConfigResponse struct {
	DefaultDomain string   `json:"default_domain"`
	AllowedOwners []string `json:"allowed_owners"`
}
