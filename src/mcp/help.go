package mcp

// helpText 是 --help 的输出：用法、全部参数与环境变量、默认值和安全约束。
// 不包含任何运行时配置值或秘密。
const helpText = `feedstock-mcp ` + Version + ` - feedstock MCP server (stdio and Streamable HTTP)

Usage:
  feedstock-mcp [--transport stdio|http] [options]
  feedstock-mcp --help
  feedstock-mcp --version

Options and environment variables (command-line flags take precedence over environment):
  --transport <stdio|http>          Transport to serve (default: stdio; env FEEDSTOCK_MCP_TRANSPORT)
  --center-url <url>                Center base URL; absolute https origin only, no path/query/fragment
                                    (required; env FEEDSTOCK_CENTER_URL)
  --pat-file <path>                 Read the PAT from a file; stdio only (env FEEDSTOCK_MCP_PAT_FILE)
  --ca-file <path>                  PEM trust anchor(s) for center and connector TLS; when set, ONLY these
                                    roots are trusted instead of the system roots (env FEEDSTOCK_MCP_CA_FILE)
  --download-dir <path>             Dedicated download directory; created 0700 if missing, otherwise it
                                    must be owned by the current user with POSIX mode 0700
                                    (required; env FEEDSTOCK_MCP_DOWNLOAD_DIR)
  --listen <host:port>              HTTP listen address, port 1..65535 (default: 127.0.0.1:8765; env FEEDSTOCK_MCP_LISTEN)
  --tls-cert <path>                 PEM server certificate for inbound HTTPS; http only (env FEEDSTOCK_MCP_TLS_CERT)
  --tls-key <path>                  PEM server private key paired with --tls-cert (env FEEDSTOCK_MCP_TLS_KEY)
  --allowed-origin <origin>         Repeatable allowed Origin (scheme://host[:port]); empty denies any Origin
                                    header (env FEEDSTOCK_MCP_ALLOWED_ORIGINS, comma separated)
  --max-download-bytes <n>          Maximum bytes per downloaded file, 1..9223372036854775807
                                    (default: 1073741824; env FEEDSTOCK_MCP_MAX_DOWNLOAD_BYTES)
  --help                            Show this help and exit 0
  --version                         Print "feedstock-mcp ` + Version + `" and exit 0

stdio PAT (stdio only):
  - The PAT comes from --pat-file / FEEDSTOCK_MCP_PAT_FILE, or from FEEDSTOCK_MCP_PAT.
  - If a PAT file is configured it is read exclusively; otherwise FEEDSTOCK_MCP_PAT is used.
  - There is no --pat option. The PAT is never sent to connectors and never logged.
  - HTTP mode ignores PAT environment variables; every POST /mcp request must carry
    "Authorization: Bearer <PAT>", verified against POST /api/v1/auth/me.

Security constraints:
  - Outbound center and connector connections require HTTPS (TLS 1.2+), verify certificate chains and
    hostnames, never follow redirects, and ignore proxy environment variables. There is no option to
    disable TLS verification.
  - Non-loopback --listen addresses require BOTH --tls-cert and --tls-key; loopback may use plain HTTP.
  - The server is stateless: POST /mcp only, no sessions, no SSE, no CORS; GET/DELETE/OPTIONS return 405.
  - stdout carries protocol messages only; logs go to stderr and never include PAT, ticket, request bodies,
    query text, purpose, file paths or downloaded content.
  - Exit codes: 0 success/EOF/signal, 1 runtime failure, 2 configuration/usage error.
`
