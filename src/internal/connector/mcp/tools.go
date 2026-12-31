package mcp

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/original-coding/feedstock/src/internal/agentguide"
)

// toolError is the safe tool error payload (code, message, request_id), rendered
// as content[0].text in an isError:true tool result.
type toolError struct {
	Code      string
	Message   string
	RequestID string
}

// toolOutcome is the result of executing one contract tool.
//
// Center tools return a full structured document in structured. Local read-only
// tools return local=true and either raw text (guide) or a minimal structured
// object rendered without schema_version/request_id (work root).
type toolOutcome struct {
	structured map[string]any
	text       string
	local      bool
	err        *toolError
	requestID  string
}

func invalidArgsOutcome(issues []ValidationIssue, rid string) toolOutcome {
	return toolOutcome{
		err:       &toolError{Code: "mcp.invalid_arguments", Message: formatValidationIssues(issues), RequestID: rid},
		requestID: rid,
	}
}

func invalidResponseOutcome(rid string) toolOutcome {
	return toolOutcome{
		err:       &toolError{Code: "mcp.center_invalid_response", RequestID: rid},
		requestID: rid,
	}
}

func unreachableOutcome(rid string) toolOutcome {
	return toolOutcome{
		err:       &toolError{Code: "mcp.center_unreachable", RequestID: rid},
		requestID: rid,
	}
}

func internalOutcome(rid string) toolOutcome {
	return toolOutcome{
		err:       &toolError{Code: "mcp.internal_error", RequestID: rid},
		requestID: rid,
	}
}

func workRootUnavailableOutcome(rid string) toolOutcome {
	return toolOutcome{
		err:       &toolError{Code: "mcp.work_root_unavailable", RequestID: rid},
		requestID: rid,
	}
}

// guideOutcome returns the shared agent guide as raw Markdown text.
func guideOutcome(rid string) toolOutcome {
	return toolOutcome{text: agentguide.Text(), local: true, requestID: rid}
}

// workRootOutcome returns the minimal {"work_root":"..."} local result.
func workRootOutcome(workRoot string, rid string) toolOutcome {
	return toolOutcome{
		structured: map[string]any{"work_root": workRoot},
		local:      true,
		requestID:  rid,
	}
}

func centerFailureOutcome(rid string, res *CenterResponse) toolOutcome {
	failure := toolFailureFromCenter(res, rid)
	effective := failure.RequestID
	if effective == "" {
		effective = rid
	}
	failure.RequestID = effective
	return toolOutcome{err: failure, requestID: effective}
}

// finishOutput projects a center document onto the tool output schema, adds
// schema_version/request_id where the tool owns them and validates the result.
// Undeclared center fields are dropped.
func finishOutput(toolName string, doc map[string]any, rid string, addSchemaVersion bool) toolOutcome {
	tool := embeddedTools.byName[toolName]
	if tool == nil || tool.OutputSchema == nil {
		return internalOutcome(rid)
	}
	projected, err := projectToSchema(tool.OutputSchema, doc)
	if err != nil {
		return invalidResponseOutcome(rid)
	}
	out, ok := projected.(map[string]any)
	if !ok {
		return invalidResponseOutcome(rid)
	}
	if addSchemaVersion {
		out["schema_version"] = "1"
	}
	out["request_id"] = rid
	if len(validateSchemaValue(tool.OutputSchema, out)) > 0 {
		return invalidResponseOutcome(rid)
	}
	return toolOutcome{structured: out, requestID: rid}
}

func toolInputSchema(name string) *Schema {
	tool := embeddedTools.byName[name]
	if tool == nil {
		return nil
	}
	return tool.InputSchema
}

func toolSearchProjects(ctx context.Context, center CenterClient, pat string, args map[string]any, rid string) toolOutcome {
	schema := toolInputSchema("feedstock_search_projects")
	if schema == nil {
		return internalOutcome(rid)
	}
	if issues := validateSchemaValue(schema, args); len(issues) > 0 {
		return invalidArgsOutcome(issues, rid)
	}

	semantic := make([]ValidationIssue, 0)
	q := ""
	if raw, ok := args["q"].(string); ok {
		q = jsTrim(raw)
	}
	searchMode := "hybrid"
	if raw, ok := args["search_mode"].(string); ok {
		searchMode = raw
	}

	connectorID := ""
	if raw, ok := args["connector_id"].(string); ok {
		normalized, valid := normalizeUUID(raw)
		if !valid {
			semantic = append(semantic, ValidationIssue{Field: "connector_id", Reason: "invalid UUID"})
		} else {
			connectorID = normalized
		}
	}

	tags := make([]string, 0)
	if rawTags, ok := args["tags"].([]any); ok {
		seen := make(map[string]struct{}, len(rawTags))
		for index, rawTag := range rawTags {
			tag, _ := rawTag.(string)
			if strings.ContainsRune(tag, '\x00') {
				semantic = append(semantic, ValidationIssue{Field: fmt.Sprintf("tags[%d]", index), Reason: "must not contain NUL"})
				continue
			}
			if _, duplicate := seen[tag]; duplicate {
				continue
			}
			seen[tag] = struct{}{}
			tags = append(tags, tag)
		}
	}

	updatedFrom, updatedTo := "", ""
	fromRaw, hasFrom := args["updated_from"].(string)
	toRaw, hasTo := args["updated_to"].(string)
	if hasFrom {
		normalized, valid := normalizeDateTime(fromRaw)
		if !valid {
			semantic = append(semantic, ValidationIssue{Field: "updated_from", Reason: "invalid date-time"})
		} else {
			updatedFrom = normalized
		}
	}
	if hasTo {
		normalized, valid := normalizeDateTime(toRaw)
		if !valid {
			semantic = append(semantic, ValidationIssue{Field: "updated_to", Reason: "invalid date-time"})
		} else {
			updatedTo = normalized
		}
	}
	if hasFrom && hasTo {
		if cmp, ok := compareRFC3339(fromRaw, toRaw); ok && cmp > 0 {
			semantic = append(semantic, ValidationIssue{Field: "updated_from", Reason: "must not be after updated_to"})
		}
	}
	if len(semantic) > 0 {
		return invalidArgsOutcome(semantic, rid)
	}

	topK := int64(10)
	if value, ok := parseJSONInteger(args["top_k"]); ok {
		topK = value
	}
	page := int64(1)
	if value, ok := parseJSONInteger(args["page"]); ok {
		page = value
	}

	query := url.Values{}
	if q != "" {
		query.Set("q", q)
		query.Set("search_mode", searchMode)
	}
	if connectorID != "" {
		query.Set("connector_id", connectorID)
	}
	for _, tag := range tags {
		query.Add("tag", tag)
	}
	if value, ok := args["classification"].(string); ok {
		query.Set("classification", value)
	}
	if value, ok := args["project_name"].(string); ok {
		query.Set("project_name", value)
	}
	if value, ok := args["path"].(string); ok {
		query.Set("path", value)
	}
	if updatedFrom != "" {
		query.Set("updated_from", updatedFrom)
	}
	if updatedTo != "" {
		query.Set("updated_to", updatedTo)
	}
	if value, ok := args["access_status"].(string); ok {
		query.Set("access_status", value)
	}
	if page >= 2 {
		query.Set("page", strconv.FormatInt(page, 10))
		query.Set("page_size", strconv.FormatInt(topK, 10))
	} else {
		query.Set("top_k", strconv.FormatInt(topK, 10))
	}

	res, err := center.Post(ctx, pat, "/api/v1/search", query, nil, rid)
	if err != nil {
		return unreachableOutcome(rid)
	}
	if validRequestID(res.XRequestID) {
		rid = res.XRequestID
	}
	if res.Status != 200 {
		return centerFailureOutcome(rid, res)
	}
	doc, ok := decodeCenterObject(res.Body)
	if !ok || doc["schema_version"] != "1" {
		return invalidResponseOutcome(rid)
	}
	return finishOutput("feedstock_search_projects", doc, rid, false)
}

func toolGetProject(ctx context.Context, center CenterClient, pat string, args map[string]any, rid string) toolOutcome {
	schema := toolInputSchema("feedstock_get_project")
	if schema == nil {
		return internalOutcome(rid)
	}
	if issues := validateSchemaValue(schema, args); len(issues) > 0 {
		return invalidArgsOutcome(issues, rid)
	}
	raw, _ := args["project_id"].(string)
	projectID, valid := normalizeUUID(raw)
	if !valid {
		return invalidArgsOutcome([]ValidationIssue{{Field: "project_id", Reason: "invalid UUID"}}, rid)
	}

	query := url.Values{}
	query.Set("project_id", projectID)
	res, err := center.Post(ctx, pat, "/api/v1/projects/detail", query, nil, rid)
	if err != nil {
		return unreachableOutcome(rid)
	}
	if validRequestID(res.XRequestID) {
		rid = res.XRequestID
	}
	if res.Status != 200 {
		return centerFailureOutcome(rid, res)
	}
	doc, ok := decodeCenterObject(res.Body)
	if !ok {
		return invalidResponseOutcome(rid)
	}
	return finishOutput("feedstock_get_project", doc, rid, true)
}

func grantMatches(doc map[string]any, resourceType, resourceID, userID, action string) bool {
	resources, ok := doc["resources"].([]any)
	if !ok || len(resources) != 1 {
		return false
	}
	resource, ok := resources[0].(map[string]any)
	if !ok {
		return false
	}
	if kind, _ := resource["type"].(string); kind != resourceType {
		return false
	}
	rawResourceID, ok := resource["id"].(string)
	if !ok {
		return false
	}
	normalizedResourceID, ok := normalizeUUID(rawResourceID)
	if !ok || normalizedResourceID != resourceID {
		return false
	}
	subject, ok := doc["subject"].(map[string]any)
	if !ok {
		return false
	}
	if kind, _ := subject["type"].(string); kind != "user" {
		return false
	}
	rawSubjectID, ok := subject["id"].(string)
	if !ok {
		return false
	}
	normalizedSubjectID, ok := normalizeUUID(rawSubjectID)
	if !ok || normalizedSubjectID != userID {
		return false
	}
	grantedAction, _ := doc["action"].(string)
	return grantedAction == action
}

func toolRequestAccess(ctx context.Context, center CenterClient, pat string, args map[string]any, rid string) toolOutcome {
	schema := toolInputSchema("feedstock_request_access")
	if schema == nil {
		return internalOutcome(rid)
	}
	if issues := validateSchemaValue(schema, args); len(issues) > 0 {
		return invalidArgsOutcome(issues, rid)
	}

	semantic := make([]ValidationIssue, 0)
	resourceType, _ := args["resource_type"].(string)
	action, _ := args["action"].(string)
	rawResourceID, _ := args["resource_id"].(string)
	resourceID, valid := normalizeUUID(rawResourceID)
	if !valid {
		semantic = append(semantic, ValidationIssue{Field: "resource_id", Reason: "invalid UUID"})
	}
	purpose, _ := args["purpose"].(string)
	if jsTrim(purpose) == "" {
		semantic = append(semantic, ValidationIssue{Field: "purpose", Reason: "must not be blank"})
	}
	if len(semantic) > 0 || !valid {
		return invalidArgsOutcome(semantic, rid)
	}

	// 1. Resolve the current user; the /mcp transport itself does not authenticate
	// against the center, so every access request resolves /auth/me first.
	meRes, err := center.Post(ctx, pat, "/api/v1/auth/me", nil, nil, rid)
	if err != nil {
		return unreachableOutcome(rid)
	}
	if validRequestID(meRes.XRequestID) {
		rid = meRes.XRequestID
	}
	if meRes.Status != 200 {
		return centerFailureOutcome(rid, meRes)
	}
	userID, ok := parseUserResponse(meRes.Body)
	if !ok {
		return invalidResponseOutcome(rid)
	}

	// 2. Submit a self-only grant request for the current PAT user.
	body := map[string]any{
		"resources": []any{map[string]any{"type": resourceType, "id": resourceID}},
		"subject":   map[string]any{"type": "user", "id": userID},
		"action":    action,
		"purpose":   purpose,
	}
	if days, ok := parseJSONInteger(args["expires_in_days"]); ok {
		body["expires_in_days"] = days
	}
	res, err := center.Post(ctx, pat, "/api/v1/grants/create", nil, body, rid)
	if err != nil {
		return unreachableOutcome(rid)
	}
	if validRequestID(res.XRequestID) {
		rid = res.XRequestID
	}
	if res.Status != 200 && res.Status != 201 {
		return centerFailureOutcome(rid, res)
	}
	doc, ok := decodeCenterObject(res.Body)
	if !ok {
		return invalidResponseOutcome(rid)
	}
	if !grantMatches(doc, resourceType, resourceID, userID, action) {
		return invalidResponseOutcome(rid)
	}
	return finishOutput("feedstock_request_access", doc, rid, true)
}

// toolGetIngestGuide returns the shared agent ingest guide as raw Markdown. It
// is local and read-only: it never calls the center and does not depend on the
// work root.
func toolGetIngestGuide(args map[string]any, rid string) toolOutcome {
	schema := toolInputSchema("feedstock_get_ingest_guide")
	if schema == nil {
		return internalOutcome(rid)
	}
	if issues := validateSchemaValue(schema, args); len(issues) > 0 {
		return invalidArgsOutcome(issues, rid)
	}
	return guideOutcome(rid)
}

// toolGetIngestWorkRoot returns the minimal work root object for this instance.
// It is local and read-only: it never calls the center. When the work root is
// unavailable it returns mcp.work_root_unavailable and never the container path.
func toolGetIngestWorkRoot(args map[string]any, rid, workRoot string, workRootOK bool) toolOutcome {
	schema := toolInputSchema("feedstock_get_ingest_work_root")
	if schema == nil {
		return internalOutcome(rid)
	}
	if issues := validateSchemaValue(schema, args); len(issues) > 0 {
		return invalidArgsOutcome(issues, rid)
	}
	if !workRootOK || workRoot == "" {
		return workRootUnavailableOutcome(rid)
	}
	return workRootOutcome(workRoot, rid)
}

// executeTool runs one contract tool; unknown tool names are rejected by the
// caller before execution.
func executeTool(ctx context.Context, center CenterClient, pat, name string, args map[string]any, requestID, workRoot string, workRootOK bool) toolOutcome {
	switch name {
	case "feedstock_search_projects":
		return toolSearchProjects(ctx, center, pat, args, requestID)
	case "feedstock_get_project":
		return toolGetProject(ctx, center, pat, args, requestID)
	case "feedstock_request_access":
		return toolRequestAccess(ctx, center, pat, args, requestID)
	case "feedstock_get_ingest_guide":
		return toolGetIngestGuide(args, requestID)
	case "feedstock_get_ingest_work_root":
		return toolGetIngestWorkRoot(args, requestID, workRoot, workRootOK)
	default:
		return internalOutcome(requestID)
	}
}
