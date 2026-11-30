package olap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	QuerySchemaVersion = 1
	MaxQueryOffset     = 1_000_000
)

var ErrDatasetUnavailable = errors.New("OLAP dataset is not available")

// QueryRequest is the private OLAP query contract.
type QueryRequest struct {
	SchemaVersion int    `json:"schemaVersion"`
	SQL           string `json:"sql"`
	Params        []any  `json:"params,omitempty"`
	MaxRows       int    `json:"maxRows,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	SkipCount     bool   `json:"skipCount,omitempty"`
	DatasetID     string `json:"datasetID,omitempty"`
}

// QueryResult is consumed by the application OLAP query client.
type QueryResult struct {
	SchemaVersion        int               `json:"schemaVersion"`
	CompatibilityVersion int               `json:"compatibilityVersion"`
	Columns              []string          `json:"columns"`
	ColumnTypes          map[string]string `json:"columnTypes,omitempty"`
	Rows                 []map[string]any  `json:"rows"`
	Total                int64             `json:"total"`
	Generations          map[string]uint64 `json:"generations"`
	Truncated            bool              `json:"truncated"`
}

// QueryEngine executes validated OLAP SQL against one application dataset.
type QueryEngine interface {
	Query(ctx context.Context, datasetRoot string, request QueryRequest) (QueryResult, error)
}

// LoadManifests returns the currently visible Manifest for every logical table.
func LoadManifests(datasetRoot string) (map[string]Manifest, error) {
	dir := filepath.Join(datasetRoot, "manifests")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: manifests directory is missing", ErrDatasetUnavailable)
		}
		return nil, fmt.Errorf("read OLAP manifests: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	manifests := make(map[string]Manifest)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		manifest, err := ReadManifest(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("load OLAP manifest %s: %w", entry.Name(), err)
		}
		if _, exists := manifests[manifest.Table]; exists {
			return nil, fmt.Errorf("duplicate OLAP manifest table %q", manifest.Table)
		}
		manifests[manifest.Table] = manifest
	}
	return manifests, nil
}

var forbiddenQueryTokens = []string{
	"ATTACH", "INSTALL", "LOAD", "COPY", "PRAGMA", "CALL", "EXPORT", "IMPORT", "VACUUM", "CHECKPOINT",
	"INSERT", "UPDATE", "DELETE", "MERGE", "ALTER", "DROP", "CREATE", "TRUNCATE",
}

var forbiddenFileFunctions = map[string]struct{}{
	"SNIFF_CSV": {}, "PARQUET_SCAN": {}, "CSV_SCAN": {}, "JSON_SCAN": {},
	"GLOB": {}, "QUERY": {}, "QUERY_TABLE": {}, "MYSQL_SCAN": {},
	"POSTGRES_SCAN": {}, "SQLITE_SCAN": {}, "ICEBERG_SCAN": {}, "DELTA_SCAN": {},
	"PARQUET_METADATA": {}, "PARQUET_SCHEMA": {}, "PARQUET_FILE_METADATA": {},
	"PARQUET_KV_METADATA": {}, "PARQUET_BLOOM_PROBE": {},
}

var allowedTableFunctions = map[string]struct{}{
	"UNNEST": {}, "GENERATE_SERIES": {}, "RANGE": {},
}

type queryToken struct {
	kind  string
	value string
}

// ValidateOLAPQuery enforces the runtime side of the read-only SQL contract.
func ValidateOLAPQuery(sql string, maxBytes int) error {
	sql = strings.TrimSpace(sql)
	if sql == "" {
		return errors.New("OLAP SQL is empty")
	}
	if maxBytes > 0 && len(sql) > maxBytes {
		return fmt.Errorf("OLAP SQL exceeds %d bytes", maxBytes)
	}
	if !regexp.MustCompile(`(?i)^\s*(SELECT|WITH)\b`).MatchString(sql) {
		return errors.New("OLAP SQL must be a read-only SELECT query")
	}

	tokens, err := tokenizeQuerySQL(sql)
	if err != nil {
		return err
	}
	clean, err := sqlWithoutQuotedAndComments(sql)
	if err != nil {
		return err
	}
	for _, pattern := range []string{
		`\bINSERT\s+INTO\b`,
		"\\bUPDATE\\s+[A-Za-z_\"`]+\\s+SET\\b",
		`\bDELETE\s+FROM\b`,
		`\bMERGE\s+INTO\b`,
		`\b(CREATE|ALTER|DROP)\s+(TABLE|VIEW|MACRO|INDEX|SCHEMA|DATABASE|SECRET|TYPE|SEQUENCE)\b`,
		`\bTRUNCATE\s+TABLE\b`,
	} {
		if regexp.MustCompile(`(?i)` + pattern).MatchString(clean) {
			return errors.New("OLAP SQL contains a write operation")
		}
	}
	if strings.Contains(strings.TrimSuffix(clean, ";"), ";") {
		return errors.New("OLAP SQL must contain exactly one statement")
	}

	for index, token := range tokens {
		if token.kind == "symbol" && token.value == ";" && nextToken(tokens, index) != nil {
			return errors.New("OLAP SQL must contain exactly one statement")
		}
		if token.kind != "word" && token.kind != "identifier" {
			continue
		}

		keyword := strings.ToUpper(token.value)
		next := nextToken(tokens, index)
		if token.kind == "word" && containsString(forbiddenQueryTokens, keyword) && !isExpressionIdentifier(tokens, index) {
			if keyword == "TRUNCATE" && next != nil && next.kind == "symbol" && next.value == "(" {
				continue
			}
			return fmt.Errorf("OLAP SQL contains forbidden token %q", keyword)
		}
		if next != nil && next.kind == "symbol" && next.value == "(" {
			if _, exists := forbiddenFileFunctions[keyword]; exists || strings.HasPrefix(keyword, "READ_") {
				return errors.New("OLAP SQL contains forbidden file reader")
			}
		}
		if token.kind != "word" || (keyword != "FROM" && keyword != "JOIN") {
			continue
		}
		if next == nil {
			continue
		}
		sourceIndex := index + 1
		for sourceIndex < len(tokens) && tokens[sourceIndex].kind == "word" {
			value := strings.ToUpper(tokens[sourceIndex].value)
			if value != "LATERAL" && value != "ONLY" {
				break
			}
			sourceIndex++
		}
		if sourceIndex >= len(tokens) {
			continue
		}
		source := tokens[sourceIndex]
		if source.kind == "string" {
			return errors.New("OLAP SQL contains forbidden file source")
		}
		afterSource := nextToken(tokens, sourceIndex)
		if (source.kind == "word" || source.kind == "identifier") && afterSource != nil && afterSource.kind == "symbol" && afterSource.value == "(" {
			if _, allowed := allowedTableFunctions[strings.ToUpper(source.value)]; !allowed {
				return errors.New("OLAP SQL contains forbidden table function")
			}
		}
	}
	return nil
}

func tokenizeQuerySQL(sql string) ([]queryToken, error) {
	tokens := make([]queryToken, 0)
	for index := 0; index < len(sql); index++ {
		char := sql[index]
		if isSQLSpace(char) {
			continue
		}
		var next byte
		if index+1 < len(sql) {
			next = sql[index+1]
		}
		if (char == '-' && next == '-') || char == '#' {
			for index+1 < len(sql) && sql[index+1] != '\n' {
				index++
			}
			continue
		}
		if char == '/' && next == '*' {
			index += 2
			for index+1 < len(sql) && !(sql[index] == '*' && sql[index+1] == '/') {
				index++
			}
			if index+1 >= len(sql) {
				return nil, errors.New("OLAP SQL contains an unterminated comment")
			}
			index++
			continue
		}
		if char == '$' {
			delimiterEnd := index + 1
			for delimiterEnd < len(sql) && isSQLTagPart(sql[delimiterEnd]) {
				delimiterEnd++
			}
			if delimiterEnd < len(sql) && sql[delimiterEnd] == '$' {
				delimiter := sql[index : delimiterEnd+1]
				end := strings.Index(sql[delimiterEnd+1:], delimiter)
				if end < 0 {
					return nil, errors.New("OLAP SQL contains an unterminated quoted value")
				}
				contentStart := delimiterEnd + 1
				tokens = append(tokens, queryToken{kind: "string", value: sql[contentStart : contentStart+end]})
				index = contentStart + end + len(delimiter) - 1
				continue
			}
		}
		if char == '\'' || char == '"' || char == '`' {
			quote := char
			value := strings.Builder{}
			closed := false
			for index++; index < len(sql); index++ {
				current := sql[index]
				if current == '\\' && quote == '\'' && index+1 < len(sql) {
					index++
					value.WriteByte(sql[index])
					continue
				}
				if current == quote {
					if index+1 < len(sql) && sql[index+1] == quote {
						value.WriteByte(quote)
						index++
						continue
					}
					closed = true
					break
				}
				value.WriteByte(current)
			}
			if !closed {
				return nil, errors.New("OLAP SQL contains an unterminated quoted value")
			}
			kind := "identifier"
			if quote == '\'' {
				kind = "string"
			}
			tokens = append(tokens, queryToken{kind: kind, value: value.String()})
			continue
		}
		if isSQLWordStart(char) {
			start := index
			for index+1 < len(sql) && isSQLWordPart(sql[index+1]) {
				index++
			}
			tokens = append(tokens, queryToken{kind: "word", value: sql[start : index+1]})
			continue
		}
		if char >= '0' && char <= '9' {
			start := index
			for index+1 < len(sql) {
				nextChar := sql[index+1]
				if (nextChar >= '0' && nextChar <= '9') || (nextChar >= 'A' && nextChar <= 'Z') ||
					(nextChar >= 'a' && nextChar <= 'z') || nextChar == '_' || nextChar == '.' {
					index++
					continue
				}
				break
			}
			tokens = append(tokens, queryToken{kind: "number", value: sql[start : index+1]})
			continue
		}
		if index+1 < len(sql) {
			operator := sql[index : index+2]
			switch operator {
			case "<=", ">=", "<>", "!=", "||", "::":
				tokens = append(tokens, queryToken{kind: "symbol", value: operator})
				index++
				continue
			}
		}
		tokens = append(tokens, queryToken{kind: "symbol", value: string(char)})
	}
	return tokens, nil
}

func nextToken(tokens []queryToken, index int) *queryToken {
	if index+1 >= len(tokens) {
		return nil
	}
	return &tokens[index+1]
}

func isExpressionIdentifier(tokens []queryToken, index int) bool {
	previous := ""
	if index > 0 {
		previous = strings.ToUpper(tokens[index-1].value)
	}
	next := ""
	if index+1 < len(tokens) {
		next = strings.ToUpper(tokens[index+1].value)
	}
	if previous == "." || previous == "AS" {
		return true
	}
	expressionPrevious := map[string]struct{}{"SELECT": {}, "DISTINCT": {}, ",": {}, "(": {}, "WHERE": {}, "AND": {}, "OR": {}, "ON": {}, "HAVING": {}, "BY": {}, "THEN": {}, "ELSE": {}, "WHEN": {}, "=": {}, "!=": {}, "<>": {}, "<": {}, ">": {}, "<=": {}, ">=": {}, "+": {}, "-": {}, "*": {}, "/": {}, "::": {}}
	expressionNext := map[string]struct{}{"FROM": {}, ",": {}, ")": {}, "AS": {}, "WHERE": {}, "GROUP": {}, "ORDER": {}, "LIMIT": {}, "OFFSET": {}, "HAVING": {}, "ON": {}, "JOIN": {}, "LEFT": {}, "RIGHT": {}, "INNER": {}, "OUTER": {}, "ASC": {}, "DESC": {}, "NULLS": {}, "COLLATE": {}, "IN": {}, "NOT": {}, "LIKE": {}, "RLIKE": {}, "REGEXP": {}, "GLOB": {}, "IS": {}, "BETWEEN": {}, "=": {}, "!=": {}, "<>": {}, "<": {}, ">": {}, "<=": {}, ">=": {}, "+": {}, "-": {}, "*": {}, "/": {}, "::": {}}
	_, previousOK := expressionPrevious[previous]
	_, nextOK := expressionNext[next]
	return previousOK && (next == "" || nextOK)
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func isSQLSpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\n' || char == '\r'
}

func isSQLWordStart(char byte) bool {
	return char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z')
}

func isSQLWordPart(char byte) bool {
	return isSQLWordStart(char) || (char >= '0' && char <= '9') || char == '$'
}

func isSQLTagPart(char byte) bool {
	return char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')
}

func sqlWithoutQuotedAndComments(sql string) (string, error) {
	length := len(sql)
	var result strings.Builder
	var quote byte
	lineComment := false
	blockComment := false

	for index := 0; index < length; index++ {
		char := sql[index]
		var next byte
		if index+1 < length {
			next = sql[index+1]
		}
		if lineComment {
			if char == '\n' {
				lineComment = false
				result.WriteByte(' ')
			}
			continue
		}
		if blockComment {
			if char == '*' && next == '/' {
				blockComment = false
				index++
				result.WriteByte(' ')
			}
			continue
		}
		if quote != 0 {
			if char == '\\' && index+1 < length {
				index++
				continue
			}
			if char == quote {
				if next == quote {
					index++
					continue
				}
				quote = 0
			}
			continue
		}
		if char == '-' && next == '-' {
			lineComment = true
			index++
			continue
		}
		if char == '#' {
			lineComment = true
			continue
		}
		if char == '/' && next == '*' {
			blockComment = true
			index++
			continue
		}
		if char == '$' {
			delimiterEnd := index + 1
			for delimiterEnd < length && isSQLTagPart(sql[delimiterEnd]) {
				delimiterEnd++
			}
			if delimiterEnd < length && sql[delimiterEnd] == '$' {
				delimiter := sql[index : delimiterEnd+1]
				end := strings.Index(sql[delimiterEnd+1:], delimiter)
				if end < 0 {
					return "", errors.New("OLAP SQL contains an unterminated string or comment")
				}
				index = delimiterEnd + end + len(delimiter)
				result.WriteByte(' ')
				continue
			}
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
			continue
		}
		result.WriteByte(char)
	}
	if quote != 0 || blockComment {
		return "", errors.New("OLAP SQL contains an unterminated string or comment")
	}
	return result.String(), nil
}
