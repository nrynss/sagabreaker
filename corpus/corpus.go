// Package corpus loads reviewed offline editions from the repository root.
package corpus

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
)

type Edition struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	Edition       string `json:"edition"`
	Provenance    string `json:"provenance"`
	Rights        string `json:"rights"`
	PermittedUse  string `json:"permitted_use"`
	SourceURL     string `json:"source_url,omitempty"`
	DownloadURL   string `json:"download_url,omitempty"`
	SourceSHA256  string `json:"source_sha256,omitempty"`
	SourceLicense string `json:"source_license,omitempty"`
	LicenseURL    string `json:"license_url,omitempty"`
	// FurtherSources lists the other files of an edition joined from several.
	FurtherSources []Source `json:"further_sources,omitempty"`
	Path           string   `json:"path"`
	SHA256         string   `json:"sha256"`
	Verified       bool     `json:"verified"`
	ChapterStarts  []int    `json:"chapter_starts"`
	PartStarts     []int    `json:"part_starts,omitempty"`
}

// Source is one downloaded file an edition was made from.
type Source struct {
	SourceURL    string `json:"source_url"`
	DownloadURL  string `json:"download_url"`
	SourceSHA256 string `json:"source_sha256"`
}

// Load returns only verified model inputs. The checked-in manifest is the
// review boundary. Never select distribution files by scanning the directory.
func Load(root fs.FS) (map[string][]byte, error) {
	raw, err := fs.ReadFile(root, "corpus/manifest.json")
	if err != nil {
		return nil, err
	}
	var editions []Edition
	if err = json.Unmarshal(raw, &editions); err != nil {
		return nil, fmt.Errorf("corpus manifest: %w", err)
	}
	out := make(map[string][]byte)
	for _, e := range editions {
		if !e.Verified {
			continue
		}
		if e.ID == "" || e.Path != "testdata/stories/"+e.ID+".txt" || e.Provenance == "" || e.Edition == "" || e.Rights == "" || e.PermittedUse == "" {
			return nil, fmt.Errorf("invalid corpus entry %q", e.ID)
		}
		if _, exists := out[e.ID]; exists {
			return nil, fmt.Errorf("duplicate corpus ID %q", e.ID)
		}
		data, err := fs.ReadFile(root, e.Path)
		if err != nil {
			return nil, err
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != e.SHA256 {
			return nil, fmt.Errorf("%s: SHA-256 mismatch: got %s, want %s", e.Path, got, e.SHA256)
		}
		out[e.ID] = data
	}
	return out, nil
}
