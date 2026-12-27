// Package setup prepares a server for Berth: folders, config, the pinned
// GitHub host keys and the systemd service.
package setup

// GitHubHostKeys are GitHub's SSH host keys. They are written to
// /etc/berth/known_hosts, the only keys git accepts when it fetches a
// project, so a server that merely claims to be github.com is refused.
//
// GitHub publishes them at https://api.github.com/meta and their
// fingerprints at
// https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints
// The test compares each key with its published fingerprint. If GitHub ever
// replaces a key, update both here and release a new version.
var GitHubHostKeys = []struct{ Type, Key, Fingerprint string }{
	{
		"ssh-ed25519",
		"AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl",
		"SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU",
	},
	{
		"ecdsa-sha2-nistp256",
		"AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=",
		"SHA256:p2QAMXNIC1TJYWeIOttrVc98/R1BUFWu3/LiyKgUfQM",
	},
	{
		"ssh-rsa",
		"AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=",
		"SHA256:uNiVztksCsDhcc0u9e8BujQXVUpKZIDTMczCvj3tD2s",
	},
}

// KnownHosts renders the keys in the format of an ssh known_hosts file.
func KnownHosts() string {
	out := "# GitHub's SSH host keys, pinned by Berth. Rewritten by \"berth setup\".\n"
	for _, k := range GitHubHostKeys {
		out += "github.com " + k.Type + " " + k.Key + "\n"
	}
	return out
}
