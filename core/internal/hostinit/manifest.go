package hostinit

import (
	"encoding/json"
	"os"
)

const ManifestPath = "/os/manifest.json"

// OSManifest is baked into every immutable read-only OS image at /os/manifest.json.
type OSManifest struct {
	Version        string            `json:"version"`
	Arch           string            `json:"arch"`
	Profile        string            `json:"profile"`
	KernelVersion  string            `json:"kernel_version"`
	BuildTime      string            `json:"build_time"`
	VerityRootHash string            `json:"verity_root_hash,omitempty"`
	Components     map[string]string `json:"components,omitempty"`
}

// ReadManifest loads /os/manifest.json (or custom path).
func ReadManifest(path string) (OSManifest, error) {
	if path == "" {
		path = ManifestPath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return OSManifest{}, err
	}
	var m OSManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return OSManifest{}, err
	}
	return m, nil
}
