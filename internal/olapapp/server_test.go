package olapapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vimrus/runtime/internal/olap"
)

func TestHealthHandlerExposesProcessIdentity(t *testing.T) {
	server := &Server{
		nodeID:    "node-a",
		port:      18083,
		version:   "test",
		startedAt: time.Now(),
	}
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d", response.Code, http.StatusOK)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["nodeID"] != "node-a" || int(body["port"].(float64)) != 18083 || int(body["pid"].(float64)) != os.Getpid() {
		t.Fatalf("unexpected health identity: %#v", body)
	}
}

type fakeQueryEngine struct {
	request olap.QueryRequest
}

func (f *fakeQueryEngine) Query(_ context.Context, _ string, request olap.QueryRequest) (olap.QueryResult, error) {
	f.request = request
	return olap.QueryResult{
		SchemaVersion:        olap.QuerySchemaVersion,
		CompatibilityVersion: olap.SQLCompatibilityVersion,
		Columns:              []string{"value"},
		ColumnTypes:          map[string]string{"value": "BIGINT"},
		Rows:                 []map[string]any{{"value": 1}},
		Total:                1,
		Generations:          map[string]uint64{"zt_bug": 1},
	}, nil
}

func TestQueryHandlerAuthAndMaxRows(t *testing.T) {
	engine := &fakeQueryEngine{}
	server := &Server{
		token:       "secret",
		datasetRoot: "/tmp/olap",
		queryEngine: engine,
		maxRows:     10,
	}
	handler := server.Handler()

	body := []byte(`{"schemaVersion":1,"sql":"SELECT 1 AS value","maxRows":100,"skipCount":true}`)
	unauthorized := httptest.NewRequest(http.MethodPost, "/v1/query", bytes.NewReader(body))
	unauthorizedResponse := httptest.NewRecorder()
	handler.ServeHTTP(unauthorizedResponse, unauthorized)
	if unauthorizedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized, got %d", unauthorizedResponse.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/query", bytes.NewReader(body))
	request.Header.Set(olapTokenHeader, "secret")
	request.Header.Set(olapSchemaHeader, "1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected response status %d: %s", response.Code, response.Body.String())
	}
	if engine.request.MaxRows != 10 {
		t.Fatalf("maxRows was not clamped: %d", engine.request.MaxRows)
	}
	var payload olap.QueryResult
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Total != 1 || len(payload.Rows) != 1 {
		t.Fatalf("unexpected query response: %#v", payload)
	}
}

func TestStatusHandler(t *testing.T) {
	server := &Server{
		token:       "secret",
		datasetRoot: filepath.Join(t.TempDir(), "missing-dataset"),
		nodeID:      "node-a",
		port:        18083,
		version:     "test",
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set(olapTokenHeader, "secret")
	request.Header.Set(olapSchemaHeader, "1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status response %d: %s", response.Code, response.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["nodeID"] != "node-a" || payload["port"].(float64) != 18083 || payload["datasetReady"] != false {
		t.Fatalf("unexpected status payload: %#v", payload)
	}
}
