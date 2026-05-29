# duckdb-mcp

MCP (Model Context Protocol) server for DuckDB, written in Go.  
Allows LLMs (Claude, GPT, etc.) to query and manipulate DuckDB databases via the standard MCP stdio transport.

## Features

- **Zero external Go dependencies** — pure stdlib + CGO with embedded DuckDB static library
- **MCP protocol 2024-11-05** — stdio JSON-RPC 2.0 transport
- **5 tools** exposed to the LLM:
  - `query` — run SELECT queries, get results as a formatted table
  - `execute` — run DDL/DML (CREATE, INSERT, UPDATE, DELETE, COPY, …)
  - `list_tables` — list all tables and views in the session
  - `describe_table` — show column names, types, constraints
  - `attach_database` — attach `.db`, `.csv`, `.parquet`, `.json` files

## Requirements

| Dependency  | Version  |
|-------------|----------|
| Go          | ≥ 1.22   |
| GCC/Clang   | any recent |
| CGO_ENABLED | 1 (default) |

The DuckDB static library (`libduckdb.a`) and header (`duckdb.h`) are included in the repo — no separate DuckDB installation needed.

## Build

```bash
CGO_ENABLED=1 go build -o duckdb-mcp .
```

To cross-compile you need the matching `libduckdb.a` for the target platform.  
Pre-built libraries are available at https://github.com/duckdb/duckdb/releases.

## Usage

### Stdio mode (default)

```bash
# In-memory database (ephemeral)
./duckdb-mcp

# Persistent database file
./duckdb-mcp /path/to/mydata.db
```

The server reads newline-delimited JSON-RPC 2.0 from **stdin** and writes responses to **stdout**.  
Log messages go to **stderr**.

### Remote mode (Streamable HTTP)

Run the server as a remote MCP that any Custom Connector–capable client can hit over HTTP:

```bash
# Public, with Bearer auth (recommended)
./duckdb-mcp --http :8080 --token "$(openssl rand -hex 32)" /path/to/mydata.db

# Localhost only, no auth
./duckdb-mcp --http 127.0.0.1:8080 /path/to/mydata.db
```

Flags / env vars:

| Flag           | Env var                | Description |
|----------------|------------------------|-------------|
| `--http ADDR`  | `DUCKDB_MCP_HTTP`      | Bind address for HTTP transport (e.g. `:8080`, `127.0.0.1:8080`). Empty = stdio mode. |
| `--token TOK`  | `DUCKDB_MCP_TOKEN`     | Bearer token clients must send as `Authorization: Bearer TOK`. |
| `--endpoint P` | `DUCKDB_MCP_ENDPOINT`  | URL path for the MCP endpoint (default `/mcp`). |
| positional arg | `DUCKDB_MCP_DB`        | DuckDB file path (default `:memory:`). |

### Configuration via `.env`

On startup the server loads a `.env` file from the current working directory and from the directory containing the binary (real environment variables always win over the file). Copy `.env.example` to `.env` and edit:

```bash
cp .env.example .env
# edit .env — set DUCKDB_MCP_TOKEN, etc.
./duckdb-mcp
```

`.env` is git-ignored, so the token doesn't end up in version control.

The HTTP server implements the **MCP Streamable HTTP** transport (spec 2025-03-26):

- `POST /mcp` — JSON-RPC requests; responds with `application/json`
- `OPTIONS /mcp` — CORS preflight
- `DELETE /mcp` — session termination (no-op)
- `Mcp-Session-Id` header — assigned on `initialize`, echoed on subsequent requests

To expose a locally running server to Claude, put it behind any HTTPS reverse proxy or tunnel (Cloudflare Tunnel, ngrok, Tailscale Funnel, Caddy, nginx, …). Custom Connectors require **HTTPS**.

```bash
# Example with ngrok
./duckdb-mcp --http 127.0.0.1:8080 --token mysecret /data/sales.db
ngrok http 8080
# → https://abc123.ngrok.app  → use https://abc123.ngrok.app/mcp as the connector URL
```

### Adding it as a Custom Connector in Claude

1. Open **Settings → Connectors → Add custom connector**.
2. **URL**: `https://your-host/mcp`
3. **Authentication**: choose *Bearer token* and paste the value of `--token`.
4. Save. Claude will call `initialize` / `tools/list` and the five DuckDB tools will be available in chat.

⚠️ Anyone with the URL + token can run arbitrary SQL against your DuckDB file (including `COPY`, `ATTACH`, reading local files). Use a long random token, serve over HTTPS, and consider passing a read-only database path or running in a sandbox.

## MCP configuration

### Claude Desktop (`claude_desktop_config.json`)

```json
{
  "mcpServers": {
    "duckdb": {
      "command": "/path/to/duckdb-mcp",
      "args": ["/path/to/your/database.db"]
    }
  }
}
```

### Claude Code / other MCP clients

```json
{
  "mcpServers": {
    "duckdb": {
      "command": "/path/to/duckdb-mcp",
      "args": []
    }
  }
}
```

## Tool reference

### `query`
Run a SELECT (or any read-only SQL) and get a markdown-style table back.

```json
{
  "name": "query",
  "arguments": { "sql": "SELECT * FROM orders WHERE amount > 1000 LIMIT 20" }
}
```

### `execute`
Run DDL or DML. Returns "Statement executed successfully." or the affected rows.

```json
{
  "name": "execute",
  "arguments": {
    "sql": "CREATE TABLE logs AS SELECT * FROM read_csv_auto('/tmp/app.csv')"
  }
}
```

### `list_tables`
List all tables and views.

```json
{ "name": "list_tables", "arguments": {} }
```

### `describe_table`
Show schema of a table.

```json
{ "name": "describe_table", "arguments": { "table": "orders" } }
```

### `attach_database`
Attach an external file so you can query it. Supports:
- `.db`  → `ATTACH … AS alias (READ_ONLY)`
- `.csv` → `CREATE VIEW alias AS SELECT * FROM read_csv_auto(…)`
- `.parquet` → `CREATE VIEW alias AS SELECT * FROM read_parquet(…)`
- `.json` / `.ndjson` → `CREATE VIEW alias AS SELECT * FROM read_json_auto(…)`

```json
{
  "name": "attach_database",
  "arguments": { "path": "/data/sales_2024.parquet", "alias": "sales" }
}
```

## Architecture

```
stdin (JSON-RPC newline-delimited)
       │
       ▼
   main.go          — JSON-RPC dispatcher, MCP protocol
       │
       ▼
duckdb_wrapper.go   — CGO thin wrapper over duckdb.h C API
       │
       ▼
  libduckdb.a        — DuckDB embedded (statically linked)
       │
       ▼
stdout (JSON-RPC responses)
```

## Example session (manual)

```bash
$ ./duckdb-mcp
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"test","version":"1"},"capabilities":{}}}
# → {"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"duckdb-mcp","version":"1.0.0"},...}}

{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute","arguments":{"sql":"CREATE TABLE t AS SELECT range AS n FROM range(5)"}}}
# → {"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"Statement executed successfully."}]}}

{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT n, n*n AS square FROM t"}}}
# → table with n and square columns
```
