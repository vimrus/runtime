//go:build duckdb

package olap

import "testing"

func TestStagingJSONFormat(t *testing.T) {
	format, err := stagingJSONFormat([]string{"chunk-1.json", "chunk-2.json"})
	if err != nil || format != "array" {
		t.Fatalf("unexpected array format: %q %v", format, err)
	}
	format, err = stagingJSONFormat([]string{"chunk-1.jsonl", "chunk-2.ndjson"})
	if err != nil || format != "newline_delimited" {
		t.Fatalf("unexpected NDJSON format: %q %v", format, err)
	}
	if _, err := stagingJSONFormat([]string{"chunk-1.json", "chunk-2.jsonl"}); err == nil {
		t.Fatal("mixed staging formats must fail")
	}
}
