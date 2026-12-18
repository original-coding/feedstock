package mcp

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// toolSearchProjects 实现 feedstock_search_projects：把工具参数映射为 POST /api/v1/search
// 查询参数，不暴露 RRF 常数/候选深度/权重等诊断参数，并投影输出为契约字段。
func (p *Processor) toolSearchProjects(ctx context.Context, args map[string]any, call *callContext) (map[string]any, *toolError) {
	var semantic []validationIssue

	q := ""
	if rawQ, ok := argString(args, "q"); ok {
		q = strings.TrimSpace(rawQ)
	}
	mode := "hybrid"
	if v, ok := argString(args, "search_mode"); ok {
		mode = v
	}
	connectorID := ""
	if raw, ok := argString(args, "connector_id"); ok {
		id, valid := normalizeUUID(raw)
		if !valid || isZeroUUID(id) {
			semantic = append(semantic, validationIssue{Field: "connector_id", Reason: "invalid UUID"})
		} else {
			connectorID = id
		}
	}
	var tags []string
	if rawTags, ok := argStringSlice(args, "tags"); ok {
		seen := make(map[string]bool, len(rawTags))
		for i, tag := range rawTags {
			if strings.ContainsRune(tag, 0) {
				semantic = append(semantic, validationIssue{Field: "tags[" + strconv.Itoa(i) + "]", Reason: "must not contain NUL"})
				continue
			}
			if seen[tag] {
				continue
			}
			seen[tag] = true
			tags = append(tags, tag)
		}
	}
	classification := ""
	if v, ok := argString(args, "classification"); ok {
		classification = v
	}
	projectName := ""
	if v, ok := argString(args, "project_name"); ok {
		projectName = v
	}
	path := ""
	if v, ok := argString(args, "path"); ok {
		path = v
	}
	accessStatus := ""
	if v, ok := argString(args, "access_status"); ok {
		accessStatus = v
	}
	var from, to *time.Time
	if raw, ok := argString(args, "updated_from"); ok {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			semantic = append(semantic, validationIssue{Field: "updated_from", Reason: "invalid date-time"})
		} else {
			from = &t
		}
	}
	if raw, ok := argString(args, "updated_to"); ok {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			semantic = append(semantic, validationIssue{Field: "updated_to", Reason: "invalid date-time"})
		} else {
			to = &t
		}
	}
	if from != nil && to != nil && from.After(*to) {
		semantic = append(semantic, validationIssue{Field: "updated_from", Reason: "must not be after updated_to"})
	}
	topK := int64(10)
	if v, ok := argInt(args, "top_k"); ok {
		topK = v
	}
	page := int64(1)
	if v, ok := argInt(args, "page"); ok {
		page = v
	}
	if len(semantic) > 0 {
		return nil, invalidArgs(semantic...)
	}

	params := url.Values{}
	if q != "" {
		params.Set("q", q)
		params.Set("search_mode", mode)
	}
	if connectorID != "" {
		params.Set("connector_id", connectorID)
	}
	for _, tag := range tags {
		params.Add("tag", tag)
	}
	if classification != "" {
		params.Set("classification", classification)
	}
	if projectName != "" {
		params.Set("project_name", projectName)
	}
	if path != "" {
		params.Set("path", path)
	}
	if from != nil {
		params.Set("updated_from", from.UTC().Format(time.RFC3339Nano))
	}
	if to != nil {
		params.Set("updated_to", to.UTC().Format(time.RFC3339Nano))
	}
	if accessStatus != "" {
		params.Set("access_status", accessStatus)
	}
	if page >= 2 {
		params.Set("page", strconv.FormatInt(page, 10))
		params.Set("page_size", strconv.FormatInt(topK, 10))
	} else {
		params.Set("top_k", strconv.FormatInt(topK, 10))
	}

	res, err := p.center.do(ctx, call.PAT, call.RequestID, "/api/v1/search", params, nil)
	if err != nil {
		return nil, toolFailureUnreachable(call.RequestID)
	}
	if res.ReqID != "" {
		call.RequestID = res.ReqID
	}
	if res.Status != 200 {
		te := toolFailureFromCenter(res, call.RequestID)
		call.RequestID = te.RequestID
		return nil, te
	}
	out, te := p.projectSearchPage(res.Body, call.RequestID)
	if te != nil {
		call.RequestID = te.RequestID
		return nil, te
	}
	return out, nil
}
