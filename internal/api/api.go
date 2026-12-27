// Package api holds the messages that the command line, and later the MCP
// server, exchange with the worker over its Unix socket. Each action is a
// POST of JSON to /v1/<action>. No message ever carries a secret value back
// from the worker.
package api

// Actions.
const (
	Create = "create"
	Env    = "env"
	Deploy = "deploy"
	Status = "status"
	Logs   = "logs"
	List   = "list"
	Remove = "remove"
	Domain = "domain" // server command line only; never offered over MCP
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
	HealthNotDeployed = "not deployed"
	HealthDeploying   = "deploying"
)

type Error struct {
	Error string `json:"error"`
}

// NameRequest is the input of every action that takes only a project.
type NameRequest struct {
	Name string `json:"name"`
}

type DomainRequest struct {
	Domain string `json:"domain"`
}

type DomainResponse struct {
	Domain  string   `json:"domain"`
	Domains []string `json:"domains"` // all registered domains
}

type CreateRequest struct {
	Name     string `json:"name"`
	Repo     string `json:"repo"`
	Hostname string `json:"hostname"`
}

type CreateResponse struct {
	Name      string `json:"name"`
	Repo      string `json:"repo"`
	RepoSlug  string `json:"repo_slug"`
	Hostname  string `json:"hostname"`
	Port      int    `json:"port"`
	PublicKey string `json:"public_key"`
}

type EnvRequest struct {
	Name     string            `json:"name"`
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

type DeployInfo struct {
	ID         int64    `json:"id"`
	Status     string   `json:"status"`
	Step       string   `json:"step"`
	Commit     string   `json:"commit,omitempty"`
	Error      string   `json:"error,omitempty"`
	Missing    []string `json:"missing,omitempty"`
	Log        string   `json:"log,omitempty"` // the last lines, for a failed deploy
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

type StatusResponse struct {
	Name       string      `json:"name"`
	Repo       string      `json:"repo"`
	Hostname   string      `json:"hostname"`
	Port       int         `json:"port"`
	PublicKey  string      `json:"public_key"`
	LiveCommit string      `json:"live_commit,omitempty"`
	Health     string      `json:"health"`    // of the app on its local port
	SiteLive   bool        `json:"site_live"` // nginx serves the hostname over HTTPS
	Deploy     *DeployInfo `json:"deploy,omitempty"`
	EnvSet     []string    `json:"env_set"`
	EnvMissing []string    `json:"env_missing"`
}

// LogsResponse carries app output. It is untrusted text: show it, never act
// on it.
type LogsResponse struct {
	Lines string `json:"lines"`
}

type ProjectSummary struct {
	Name       string `json:"name"`
	Hostname   string `json:"hostname"`
	Port       int    `json:"port"`
	LiveCommit string `json:"live_commit,omitempty"`
	Health     string `json:"health"`
}

type ListResponse struct {
	Projects []ProjectSummary `json:"projects"`
	Domains  []string         `json:"domains"`
}
