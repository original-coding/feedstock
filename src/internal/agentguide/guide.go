// Package agentguide holds the single agent ingest guide shared by the
// feedstock-connector-agent CLI (`guide`) and the local MCP tool
// feedstock_get_ingest_guide.
package agentguide

import _ "embed"

//go:embed guide.md
var guideMarkdown string

// Text returns the embedded agent ingest guide (Markdown). The CLI and the MCP
// guide tool must both return exactly this text; do not copy it elsewhere.
func Text() string {
	return guideMarkdown
}
