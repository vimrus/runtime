package olapapp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/vimrus/runtime/internal/olap"
)

const (
	olapTokenHeader  = "X-Zentao-OLAP-Token"
	olapSchemaHeader = "X-Zentao-OLAP-Schema"
	maxQueryBytes    = 256 * 1024
)

// Server exposes private sidecar publish and query endpoints.
type Server struct {
	token       string
	dataRoot    string
	datasetRoot string
	queryEngine olap.QueryEngine
	publisher   *olap.Publisher
	maxRows     int
	nodeID      string
	port        int
	version     string
	startedAt   time.Time
}

// NewServer creates an HTTP sidecar facade.
func NewServer(options Options, queryEngine olap.QueryEngine, publisher *olap.Publisher, version string, startedAt time.Time) (*Server, error) {
	if queryEngine == nil || publisher == nil {
		return nil, errors.New("OLAP server dependencies are required")
	}
	return &Server{
		token:       options.Token,
		dataRoot:    options.DataRoot,
		datasetRoot: options.DatasetRoot,
		queryEngine: queryEngine,
		publisher:   publisher,
		maxRows:     options.OLAP.MaxRows,
		nodeID:      options.NodeID,
		port:        listenPortOrZero(options.Listen),
		version:     version,
		startedAt:   startedAt,
	}, nil
}

// Handler returns the complete sidecar HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.HandleFunc("/v1/status", s.authorizeMethod(http.MethodGet, s.status, 0))
	mux.HandleFunc("/v1/query", s.authorize(s.query, maxQueryBytes))
	mux.HandleFunc("/v1/publish", s.authorize(s.publish, maxQueryBytes))
	mux.HandleFunc("/v1/unpublish", s.authorize(s.unpublish, maxQueryBytes))
	mux.HandleFunc("/v1/dataset/claim", s.authorize(s.claimDataset, maxQueryBytes))
	mux.HandleFunc("/internal/runtime/olap/v1/status", s.authorizeMethod(http.MethodGet, s.status, 0))
	mux.HandleFunc("/internal/runtime/olap/v1/query", s.authorize(s.query, maxQueryBytes))
	mux.HandleFunc("/internal/runtime/olap/v1/publish", s.authorize(s.publish, maxQueryBytes))
	mux.HandleFunc("/internal/runtime/olap/v1/unpublish", s.authorize(s.unpublish, maxQueryBytes))
	mux.HandleFunc("/internal/runtime/olap/v1/dataset/claim", s.authorize(s.claimDataset, maxQueryBytes))
	return mux
}

func (s *Server) health(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		writer.Header().Set("Allow", http.MethodGet)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "GET is required")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"status":    "ok",
		"duckdb":    olap.DuckDBSupported(),
		"nodeID":    s.nodeID,
		"port":      s.port,
		"pid":       os.Getpid(),
		"version":   s.version,
		"startedAt": s.startedAt,
	})
}

func (s *Server) authorize(next http.HandlerFunc, limit int64) http.HandlerFunc {
	return s.authorizeMethod(http.MethodPost, next, limit)
}

func (s *Server) authorizeMethod(method string, next http.HandlerFunc, limit int64) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != method {
			writer.Header().Set("Allow", method)
			writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", method+" is required")
			return
		}
		if !constantTimeEqual(s.token, request.Header.Get(olapTokenHeader)) {
			writeError(writer, http.StatusUnauthorized, "unauthenticated", "OLAP authentication required")
			return
		}
		if request.Header.Get(olapSchemaHeader) != "1" {
			writeError(writer, http.StatusBadRequest, "unsupported_schema", "unsupported OLAP schema")
			return
		}
		if limit > 0 {
			request.Body = http.MaxBytesReader(writer, request.Body, limit)
		}
		next(writer, request)
	}
}

func (s *Server) status(writer http.ResponseWriter, request *http.Request) {
	manifests, err := olap.LoadManifests(s.datasetRoot)
	if err != nil && !errors.Is(err, olap.ErrDatasetUnavailable) {
		writeError(writer, http.StatusInternalServerError, "status_failed", err.Error())
		return
	}
	tables := make([]map[string]any, 0, len(manifests))
	for table, manifest := range manifests {
		tables = append(tables, map[string]any{
			"table":       table,
			"generation":  manifest.Generation,
			"rowCount":    manifest.RowCount,
			"publishedAt": manifest.PublishedAt,
		})
	}
	sort.Slice(tables, func(left, right int) bool {
		return tables[left]["table"].(string) < tables[right]["table"].(string)
	})
	datasetID, _, datasetErr := olap.ReadDatasetID(s.datasetRoot)
	datasetError := ""
	if datasetErr != nil {
		datasetError = datasetErr.Error()
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"dataRoot":      s.dataRoot,
		"datasetID":     datasetID,
		"datasetError":  datasetError,
		"running":       true,
		"healthy":       true,
		"nodeID":        s.nodeID,
		"port":          s.port,
		"version":       s.version,
		"startedAt":     s.startedAt,
		"datasetReady":  len(tables) > 0,
		"manifestCount": len(tables),
		"manifests":     tables,
	})
}

func (s *Server) query(writer http.ResponseWriter, request *http.Request) {
	var payload olap.QueryRequest
	if err := decodeOneJSON(request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if payload.MaxRows <= 0 || payload.MaxRows > s.maxRows {
		payload.MaxRows = s.maxRows
	}
	result, err := s.queryEngine.Query(request.Context(), s.datasetRoot, payload)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, olap.ErrDatasetMismatch), errors.Is(err, olap.ErrDatasetUnbound):
			writeError(writer, http.StatusConflict, datasetErrorCode(err), err.Error())
			return
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		case errors.Is(err, olap.ErrDatasetUnavailable):
			status = http.StatusServiceUnavailable
		}
		writeError(writer, status, "query_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) publish(writer http.ResponseWriter, request *http.Request) {
	var payload olap.PublishRequest
	if err := decodeOneJSON(request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := s.publisher.Publish(request.Context(), payload)
	if err != nil {
		if code := datasetErrorCode(err); code != "" {
			writeError(writer, http.StatusConflict, code, err.Error())
			return
		}
		writeError(writer, http.StatusBadRequest, "publish_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) unpublish(writer http.ResponseWriter, request *http.Request) {
	var payload olap.UnpublishRequest
	if err := decodeOneJSON(request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	result, err := s.publisher.Unpublish(request.Context(), payload)
	if err != nil {
		if code := datasetErrorCode(err); code != "" {
			writeError(writer, http.StatusConflict, code, err.Error())
			return
		}
		writeError(writer, http.StatusBadRequest, "unpublish_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

// claimDataset binds the application's dataset identity to an unbound data
// root and returns the identity now in effect.
func (s *Server) claimDataset(writer http.ResponseWriter, request *http.Request) {
	var payload olap.DatasetClaimRequest
	if err := decodeOneJSON(request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if payload.SchemaVersion != olap.DatasetSchemaVersion {
		writeError(writer, http.StatusBadRequest, "unsupported_schema", "unsupported OLAP dataset schema")
		return
	}
	result, err := olap.ClaimDataset(s.datasetRoot, payload.DatasetID)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "claim_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func datasetErrorCode(err error) string {
	switch {
	case errors.Is(err, olap.ErrDatasetMismatch):
		return "olap_dataset_mismatch"
	case errors.Is(err, olap.ErrDatasetUnbound):
		return "olap_dataset_unbound"
	}
	return ""
}

func decodeOneJSON(request *http.Request, target any) error {
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode OLAP request: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return errors.New("OLAP request must contain exactly one JSON object")
	} else if !errors.Is(err, io.EOF) {
		return errors.New("OLAP request must contain exactly one JSON object")
	}
	return nil
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

func constantTimeEqual(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

func listenPortOrZero(address string) int {
	port, _ := listenPort(address)
	return port
}
