package setup

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// A mistyped key would lock every project out of GitHub; a wrong one would
// trust the wrong server. So check each key against its fingerprint.
func TestGitHubHostKeysMatchFingerprints(t *testing.T) {
	if len(GitHubHostKeys) != 3 {
		t.Fatalf("expected the Ed25519, ECDSA and RSA keys, got %d", len(GitHubHostKeys))
	}
	for _, k := range GitHubHostKeys {
		raw, err := base64.StdEncoding.DecodeString(k.Key)
		if err != nil {
			t.Errorf("%s: %v", k.Type, err)
			continue
		}
		sum := sha256.Sum256(raw)
		if got := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]); got != k.Fingerprint {
			t.Errorf("%s: fingerprint %s, want %s", k.Type, got, k.Fingerprint)
		}
		// The key blob starts with its own type name.
		if !strings.Contains(string(raw[:32]), k.Type) {
			t.Errorf("%s: the key is of another type", k.Type)
		}
	}
	if got := strings.Count(KnownHosts(), "\ngithub.com "); got != 3 {
		t.Errorf("KnownHosts has %d key lines", got)
	}
}
