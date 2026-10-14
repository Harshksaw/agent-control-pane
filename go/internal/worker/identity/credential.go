package identity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// CredentialFileName is the credential file inside the state directory.
const CredentialFileName = "credential.json"

// Credential is what `ro-worker join` stores: the control plane it joined and
// the worker's secret (rowk_…). The file is readable by its owner only.
type Credential struct {
	ServerURL string `json:"server_url"`
	Secret    string `json:"secret"`
}

// LoadCredential reads the credential in dir. A missing file is an error
// wrapping fs.ErrNotExist.
func LoadCredential(dir string) (Credential, error) {
	data, err := os.ReadFile(filepath.Join(dir, CredentialFileName))
	if err != nil {
		return Credential{}, err
	}
	var c Credential
	if err := json.Unmarshal(data, &c); err != nil {
		return Credential{}, fmt.Errorf("parse %s: %w", CredentialFileName, err)
	}
	if c.ServerURL == "" || c.Secret == "" {
		return Credential{}, fmt.Errorf("%s lacks server_url or secret; run ro-worker join again", CredentialFileName)
	}
	return c, nil
}

// SaveCredential replaces the credential in dir.
func SaveCredential(dir string, c Credential) error {
	return writeJSON(dir, CredentialFileName, c)
}
