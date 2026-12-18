package mcp

import (
	"context"
	"net/url"
)

// toolGetProject 实现 feedstock_get_project：POST /api/v1/projects/detail?project_id=<uuid>。
func (p *Processor) toolGetProject(ctx context.Context, args map[string]any, call *callContext) (map[string]any, *toolError) {
	var semantic []validationIssue
	projectID := ""
	if raw, ok := argString(args, "project_id"); ok {
		id, valid := normalizeUUID(raw)
		if !valid || isZeroUUID(id) {
			semantic = append(semantic, validationIssue{Field: "project_id", Reason: "invalid UUID"})
		} else {
			projectID = id
		}
	}
	if len(semantic) > 0 {
		return nil, invalidArgs(semantic...)
	}
	return p.fetchProjectDetail(ctx, call, projectID)
}

// fetchProjectDetail 调用中心详情并返回符合 get_project outputSchema 的结果（含 schema_version/request_id）。
func (p *Processor) fetchProjectDetail(ctx context.Context, call *callContext, projectID string) (map[string]any, *toolError) {
	q := url.Values{}
	q.Set("project_id", projectID)
	res, err := p.center.do(ctx, call.PAT, call.RequestID, "/api/v1/projects/detail", q, nil)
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
	doc, err := decodeCenterObject(res.Body)
	if err != nil {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: call.RequestID}
	}
	out, te := p.projectProjectDetail(doc, call.RequestID)
	if te != nil {
		call.RequestID = te.RequestID
		return nil, te
	}
	return out, nil
}
