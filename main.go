package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
)

// ─── JSON-RPC 2.0 types ───────────────────────────────────────────────────────

type JSONRPCRequest struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method"`
	Params  json.RawMessage  `json:"params,omitempty"`
}

type JSONRPCResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Result  interface{}      `json:"result,omitempty"`
	Error   *JSONRPCError    `json:"error,omitempty"`
}

type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
	Capabilities    Capabilities `json:"capabilities"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Capabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

type ToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"inputSchema"`
}

type InputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties"`
	Required   []string            `json:"required,omitempty"`
}

type Property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type CallToolResult struct {
	Content []ContentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ─── Server ───────────────────────────────────────────────────────────────────

type Server struct {
	db *DuckDB
}

func NewServer(dbPath string) (*Server, error) {
	db, err := openDuckDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open DuckDB at %q: %w", dbPath, err)
	}
	return &Server{db: db}, nil
}

func (s *Server) Close() {
	if s.db != nil {
		s.db.Close()
	}
}

func (s *Server) handle(req JSONRPCRequest) *JSONRPCResponse {
	resp := &JSONRPCResponse{JSONRPC: "2.0", ID: req.ID}

	switch req.Method {
	case "initialize":
		resp.Result = InitializeResult{
			ProtocolVersion: "2024-11-05",
			ServerInfo:      ServerInfo{Name: "duckdb-mcp", Version: "1.0.0"},
			Capabilities:    Capabilities{Tools: &ToolsCapability{ListChanged: false}},
		}
	case "notifications/initialized", "ping":
		return nil
	case "tools/list":
		resp.Result = ToolsListResult{Tools: s.toolList()}
	case "tools/call":
		var params CallToolParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			resp.Error = &JSONRPCError{Code: -32600, Message: "invalid params: " + err.Error()}
			return resp
		}
		resp.Result = s.callTool(params)
	default:
		resp.Error = &JSONRPCError{Code: -32601, Message: "method not found: " + req.Method}
	}

	return resp
}

func (s *Server) toolList() []Tool {
	return []Tool{
		{
			Name:        "query",
			Description: "Execute a SQL SELECT query against DuckDB and return results as a formatted table.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"sql": {Type: "string", Description: "SQL SELECT query to execute"},
				},
				Required: []string{"sql"},
			},
		},
		{
			Name:        "execute",
			Description: "Execute a DML/DDL statement (INSERT, UPDATE, DELETE, CREATE, DROP, COPY, etc.).",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"sql": {Type: "string", Description: "SQL statement to execute"},
				},
				Required: []string{"sql"},
			},
		},
		{
			Name:        "list_tables",
			Description: "List all tables and views in the current DuckDB session.",
			InputSchema: InputSchema{Type: "object", Properties: map[string]Property{}},
		},
		{
			Name:        "describe_table",
			Description: "Show the schema (column names, types, constraints) of a table or view.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"table": {Type: "string", Description: "Table or view name"},
				},
				Required: []string{"table"},
			},
		},
		{
			Name:        "attach_database",
			Description: "Attach a DuckDB file, CSV, Parquet, or JSON file to the session for querying.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"path":  {Type: "string", Description: "File path (.db, .csv, .parquet, .json)"},
					"alias": {Type: "string", Description: "Optional alias to use as table/database name"},
				},
				Required: []string{"path"},
			},
		},
	}
}

func argString(args map[string]interface{}, key string) (string, bool) {
	v, ok := args[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func (s *Server) callTool(params CallToolParams) CallToolResult {
	var args map[string]interface{}
	if params.Arguments != nil {
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return errResult("invalid arguments: " + err.Error())
		}
	}
	if args == nil {
		args = map[string]interface{}{}
	}

	switch params.Name {
	case "query":
		sql, ok := argString(args, "sql")
		if !ok || strings.TrimSpace(sql) == "" {
			return errResult("'sql' argument is required")
		}
		return s.toolQuery(sql)
	case "execute":
		sql, ok := argString(args, "sql")
		if !ok || strings.TrimSpace(sql) == "" {
			return errResult("'sql' argument is required")
		}
		return s.toolExecute(sql)
	case "list_tables":
		return s.toolListTables()
	case "describe_table":
		table, ok := argString(args, "table")
		if !ok || strings.TrimSpace(table) == "" {
			return errResult("'table' argument is required")
		}
		return s.toolDescribeTable(table)
	case "attach_database":
		path, ok := argString(args, "path")
		if !ok || strings.TrimSpace(path) == "" {
			return errResult("'path' argument is required")
		}
		alias, _ := argString(args, "alias")
		return s.toolAttachDatabase(path, alias)
	default:
		return errResult("unknown tool: " + params.Name)
	}
}

func (s *Server) toolQuery(sql string) CallToolResult {
	result := s.db.Query(sql)
	if result.Error != "" {
		return errResult("SQL error: " + result.Error)
	}
	return okResult(formatTable(result))
}

func (s *Server) toolExecute(sql string) CallToolResult {
	result := s.db.Query(sql)
	if result.Error != "" {
		return errResult("SQL error: " + result.Error)
	}
	if len(result.Rows) == 0 {
		return okResult("Statement executed successfully.")
	}
	return okResult(fmt.Sprintf("Executed successfully.\n\n%s", formatTable(result)))
}

func (s *Server) toolListTables() CallToolResult {
	result := s.db.Query(`
		SELECT table_schema, table_name, table_type
		FROM information_schema.tables
		WHERE table_schema NOT IN ('information_schema', 'pg_catalog')
		ORDER BY table_schema, table_name`)
	if result.Error != "" {
		result = s.db.Query("SHOW TABLES")
		if result.Error != "" {
			return errResult("failed to list tables: " + result.Error)
		}
	}
	if len(result.Rows) == 0 {
		return okResult("No tables found in the database.")
	}
	return okResult(formatTable(result))
}

func (s *Server) toolDescribeTable(table string) CallToolResult {
	result := s.db.Query(fmt.Sprintf("DESCRIBE %s", table))
	if result.Error != "" {
		return errResult(fmt.Sprintf("failed to describe %q: %s", table, result.Error))
	}
	if len(result.Rows) == 0 {
		return okResult(fmt.Sprintf("Table %q not found or empty.", table))
	}
	return okResult(fmt.Sprintf("Schema of %q:\n\n%s", table, formatTable(result)))
}

func (s *Server) toolAttachDatabase(path, alias string) CallToolResult {
	if alias == "" {
		alias = fileAlias(path)
	}
	lower := strings.ToLower(path)
	var sql string
	switch {
	case strings.HasSuffix(lower, ".csv"):
		sql = fmt.Sprintf("CREATE OR REPLACE VIEW %s AS SELECT * FROM read_csv_auto('%s')", alias, path)
	case strings.HasSuffix(lower, ".parquet"):
		sql = fmt.Sprintf("CREATE OR REPLACE VIEW %s AS SELECT * FROM read_parquet('%s')", alias, path)
	case strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".ndjson"):
		sql = fmt.Sprintf("CREATE OR REPLACE VIEW %s AS SELECT * FROM read_json_auto('%s')", alias, path)
	default:
		sql = fmt.Sprintf("ATTACH '%s' AS %s (READ_ONLY)", path, alias)
	}
	result := s.db.Query(sql)
	if result.Error != "" {
		return errResult(fmt.Sprintf("failed to attach %q: %s", path, result.Error))
	}
	return okResult(fmt.Sprintf("Attached %q as %q. You can now query it, e.g.:\n  SELECT * FROM %s LIMIT 10", path, alias, alias))
}

// ─── Formatting ───────────────────────────────────────────────────────────────

func formatTable(result QueryResult) string {
	if len(result.Columns) == 0 {
		return "(no columns)"
	}
	widths := make([]int, len(result.Columns))
	for i, col := range result.Columns {
		widths[i] = len(col)
	}
	for _, row := range result.Rows {
		for i, cell := range row {
			if s := cellStr(cell); len(s) > widths[i] {
				widths[i] = len(s)
			}
		}
	}
	for i := range widths {
		if widths[i] > 80 {
			widths[i] = 80
		}
	}

	var sb strings.Builder
	sb.WriteString("| ")
	for i, col := range result.Columns {
		sb.WriteString(padRight(col, widths[i]))
		sb.WriteString(" | ")
	}
	sb.WriteByte('\n')
	sb.WriteString("|")
	for _, w := range widths {
		sb.WriteString(strings.Repeat("-", w+2))
		sb.WriteString("|")
	}
	sb.WriteByte('\n')
	for _, row := range result.Rows {
		sb.WriteString("| ")
		for i, cell := range row {
			s := cellStr(cell)
			if len(s) > widths[i] {
				s = s[:widths[i]-1] + "…"
			}
			sb.WriteString(padRight(s, widths[i]))
			sb.WriteString(" | ")
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(fmt.Sprintf("\n%d row(s) returned.", len(result.Rows)))
	return sb.String()
}

func cellStr(v interface{}) string {
	if v == nil {
		return "NULL"
	}
	return fmt.Sprintf("%v", v)
}

func padRight(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

func fileAlias(path string) string {
	base := path
	if idx := strings.LastIndexAny(path, "/\\"); idx >= 0 {
		base = path[idx+1:]
	}
	if idx := strings.LastIndex(base, "."); idx > 0 {
		base = base[:idx]
	}
	var sb strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteRune('_')
		}
	}
	if alias := sb.String(); alias != "" {
		return alias
	}
	return "db"
}

func okResult(text string) CallToolResult {
	return CallToolResult{Content: []ContentItem{{Type: "text", Text: text}}}
}

func errResult(msg string) CallToolResult {
	return CallToolResult{Content: []ContentItem{{Type: "text", Text: msg}}, IsError: true}
}

// ─── Main ────────────────────────────────────────────────────────────────────

func main() {
	log.SetOutput(os.Stderr)

	// Load .env files (real env vars always win). Look next to the binary
	// and in the working directory so both `./duckdb-mcp` and `cd somewhere
	// && /path/to/duckdb-mcp` pick it up.
	if exe, err := os.Executable(); err == nil {
		loadDotEnv(exe[:strings.LastIndex(exe, "/")+1] + ".env")
	}
	loadDotEnv(".env")

	fs := flag.NewFlagSet("duckdb-mcp", flag.ExitOnError)
	httpAddr := fs.String("http", os.Getenv("DUCKDB_MCP_HTTP"), "Run as remote MCP over Streamable HTTP on this address (e.g. :8080 or 127.0.0.1:8080). Also DUCKDB_MCP_HTTP. Empty = stdio mode.")
	httpEndpoint := fs.String("endpoint", envOr("DUCKDB_MCP_ENDPOINT", "/mcp"), "HTTP path for the MCP endpoint. Also DUCKDB_MCP_ENDPOINT.")
	token := fs.String("token", os.Getenv("DUCKDB_MCP_TOKEN"), "Bearer token required from clients. Also DUCKDB_MCP_TOKEN (.env supported). Empty = no auth — only safe on localhost.")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: duckdb-mcp [flags] [db-path]\n\nFlags:\n")
		fs.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nDB path can also be set via DUCKDB_MCP_DB (a .env file in the\nworking directory or next to the binary is loaded automatically).\nIf neither is provided, an in-memory database is used.\n")
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}

	dbPath := ":memory:"
	switch {
	case fs.NArg() > 0:
		dbPath = fs.Arg(0)
	case os.Getenv("DUCKDB_MCP_DB") != "":
		dbPath = os.Getenv("DUCKDB_MCP_DB")
	}

	server, err := NewServer(dbPath)
	if err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}
	defer server.Close()

	if *httpAddr != "" {
		log.Printf("DuckDB MCP server started (database: %s, transport: http)", dbPath)
		if *token == "" && !isLocalAddr(*httpAddr) {
			log.Printf("WARNING: --token is empty and address is non-local — anyone reachable can query the database.")
		}
		if err := runHTTP(*httpAddr, *token, *httpEndpoint, server); err != nil {
			log.Fatalf("HTTP server error: %v", err)
		}
		return
	}

	log.Printf("DuckDB MCP server started (database: %s, transport: stdio)", dbPath)
	runStdio(server)
}

func runStdio(server *Server) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 10*1024*1024), 10*1024*1024)
	writer := bufio.NewWriter(os.Stdout)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		var req JSONRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			resp := JSONRPCResponse{
				JSONRPC: "2.0",
				Error:   &JSONRPCError{Code: -32700, Message: "parse error: " + err.Error()},
			}
			writeResponse(writer, resp)
			continue
		}
		if resp := server.handle(req); resp != nil {
			writeResponse(writer, *resp)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("stdin error: %v", err)
	}
}

func isLocalAddr(addr string) bool {
	host := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		host = addr[:i]
	}
	switch host {
	case "", "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	}
	return false
}

func writeResponse(w *bufio.Writer, resp JSONRPCResponse) {
	data, _ := json.Marshal(resp)
	w.Write(data)
	w.WriteByte('\n')
	w.Flush()
}
