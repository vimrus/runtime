package olap

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// retiredDir holds the retirement ledger. A part leaves query visibility when
// a Manifest stops referencing it, but nodes that loaded the previous Manifest
// may still be reading it. Cleanup must measure its grace period from that
// moment, not from the part's mtime, otherwise a long-lived part replaced a
// second ago is deleted under a running query on another NFS client.
const retiredDir = "retired"

// RetiredParts records parts that one publish or unpublish removed from a
// Manifest.
type RetiredParts struct {
	Table      string    `json:"table"`
	Generation uint64    `json:"generation"`
	RetiredAt  time.Time `json:"retiredAt"`
	Paths      []string  `json:"paths"`
}

// writeRetiredLedger records retired parts before the Manifest swap. Writing
// first is safe: Cleanup always keeps parts that are still active, and a crash
// between the ledger and the swap only leaves a ledger entry for parts that
// remain referenced.
func writeRetiredLedger(datasetRoot, name string, entry RetiredParts) error {
	if len(entry.Paths) == 0 {
		return nil
	}
	dir := filepath.Join(datasetRoot, retiredDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create OLAP retired ledger: %w", err)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode OLAP retired ledger: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".retired-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create OLAP retired ledger temp file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("write OLAP retired ledger: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync OLAP retired ledger: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close OLAP retired ledger: %w", err)
	}
	if err := os.Rename(tempPath, filepath.Join(dir, name+".json")); err != nil {
		return fmt.Errorf("publish OLAP retired ledger: %w", err)
	}
	return nil
}

// retiredLedgerFile pairs one ledger file with its decoded entry.
type retiredLedgerFile struct {
	path  string
	entry RetiredParts
}

// loadRetiredLedger returns the latest retirement time of every recorded
// part together with the ledger files. Unreadable entries are skipped so a
// single corrupt file never blocks cleanup; their parts fall back to the
// mtime rule, which can only delay deletion of files the ledger did not see.
func loadRetiredLedger(datasetRoot string) (map[string]time.Time, []retiredLedgerFile, error) {
	dir := filepath.Join(datasetRoot, retiredDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]time.Time{}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read OLAP retired ledger: %w", err)
	}
	retiredAt := make(map[string]time.Time)
	files := make([]retiredLedgerFile, 0, len(entries))
	for _, item := range entries {
		if item.IsDir() || !strings.HasSuffix(item.Name(), ".json") || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, item.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry RetiredParts
		if err := json.Unmarshal(data, &entry); err != nil || entry.RetiredAt.IsZero() {
			continue
		}
		for _, part := range entry.Paths {
			key := filepath.ToSlash(filepath.Clean(filepath.FromSlash(part)))
			if current, exists := retiredAt[key]; !exists || entry.RetiredAt.After(current) {
				retiredAt[key] = entry.RetiredAt
			}
		}
		files = append(files, retiredLedgerFile{path: path, entry: entry})
	}
	return retiredAt, files, nil
}

// retiredPaths returns the parts referenced by previous but not by next.
func retiredPaths(previous Manifest, next *Manifest) []string {
	keep := make(map[string]struct{})
	if next != nil {
		for _, path := range next.PartPaths() {
			keep[path] = struct{}{}
		}
	}
	retired := make([]string, 0)
	for _, path := range previous.PartPaths() {
		if _, exists := keep[path]; !exists {
			retired = append(retired, path)
		}
	}
	return retired
}
