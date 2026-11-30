//go:build duckdb

package olapapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vimrus/runtime/internal/olap"
)

func TestQueryEndpointUsesPublishedParquet(t *testing.T) {
	root := t.TempDir()
	datasetRoot := filepath.Join(root, "dataset")
	stagingRoot := filepath.Join(root, "staging")
	writer, err := olap.NewDuckDBWriter(1, "256MB")
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := olap.NewPublisher(olap.PublisherConfig{
		DatasetRoot: datasetRoot,
		StagingRoot: stagingRoot,
	}, writer)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := olap.NewDuckDBQueryEngine(1, "256MB", 10*time.Second, 100, 1)
	if err != nil {
		t.Fatal(err)
	}

	syncID := "zt_bug-g0-snapshot"
	stagingDir := filepath.Join(stagingRoot, syncID)
	if err := os.MkdirAll(stagingDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(stagingDir, "chunk-000001.json"),
		[]byte("[{\"id\":1,\"status\":\"active\",\"deleted\":0,\"execution\":0,\"product\":0,\"severity\":1,\"resolution\":\"\"}]\n"),
		0o640,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(stagingDir, "chunk-000002.json"),
		[]byte("[{\"id\":2,\"status\":\"closed\",\"deleted\":0,\"execution\":0,\"product\":0,\"severity\":1,\"resolution\":\"fixed\"}]\n"),
		0o640,
	); err != nil {
		t.Fatal(err)
	}

	schema := olap.Schema{
		Version:    olap.DatasetSchemaVersion,
		Table:      "zt_bug",
		PrimaryKey: "id",
		Columns: []olap.Column{
			{Name: "id", Type: "BIGINT"},
			{Name: "status", Type: "VARCHAR"},
			{Name: "deleted", Type: "BIGINT"},
			{Name: "execution", Type: "BIGINT"},
			{Name: "product", Type: "BIGINT"},
			{Name: "severity", Type: "BIGINT"},
			{Name: "resolution", Type: "VARCHAR"},
		},
	}
	publishBody, err := json.Marshal(olap.PublishRequest{
		SchemaVersion:      olap.DatasetSchemaVersion,
		Table:              "zt_bug",
		Mode:               olap.ModeSnapshot,
		SyncID:             syncID,
		ExpectedGeneration: 0,
		Schema:             schema,
	})
	if err != nil {
		t.Fatal(err)
	}

	server := &Server{
		token:       "secret",
		datasetRoot: datasetRoot,
		queryEngine: engine,
		publisher:   publisher,
		maxRows:     10,
	}

	publishRequest := httptest.NewRequest(http.MethodPost, "/v1/publish", bytes.NewReader(publishBody))
	publishRequest.Header.Set(olapTokenHeader, "secret")
	publishRequest.Header.Set(olapSchemaHeader, "1")
	publishResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(publishResponse, publishRequest)
	if publishResponse.Code != http.StatusOK {
		t.Fatalf("unexpected publish status %d: %s", publishResponse.Code, publishResponse.Body.String())
	}

	body := []byte(`{"schemaVersion":1,"sql":"SELECT id, status FROM zt_bug ORDER BY id","maxRows":10}`)
	request := httptest.NewRequest(http.MethodPost, "/v1/query", bytes.NewReader(body))
	request.Header.Set(olapTokenHeader, "secret")
	request.Header.Set(olapSchemaHeader, "1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected response status %d: %s", response.Code, response.Body.String())
	}

	var result olap.QueryResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Rows) != 2 || result.Rows[0]["status"] != "active" {
		t.Fatalf("unexpected query result: %#v", result)
	}
	if result.Generations["zt_bug"] != 1 {
		t.Fatalf("unexpected manifest generation: %#v", result.Generations)
	}
}
