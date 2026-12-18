package mcp

import (
	"context"
	"encoding/json"
	"strings"
)

// toolRequestAccess 实现 feedstock_request_access：以当前 PAT 所属用户身份提交访问申请。
// 受益人固定为当前用户；只允许 view/fetch_raw；不发送 manage_grants，不代他人申请。
func (p *Processor) toolRequestAccess(ctx context.Context, args map[string]any, call *callContext) (map[string]any, *toolError) {
	var semantic []validationIssue
	resourceType, _ := argString(args, "resource_type")
	action, _ := argString(args, "action")
	resourceID := ""
	if raw, ok := argString(args, "resource_id"); ok {
		id, valid := normalizeUUID(raw)
		if !valid || isZeroUUID(id) {
			semantic = append(semantic, validationIssue{Field: "resource_id", Reason: "invalid UUID"})
		} else {
			resourceID = id
		}
	}
	purpose, _ := argString(args, "purpose")
	if strings.TrimSpace(purpose) == "" {
		semantic = append(semantic, validationIssue{Field: "purpose", Reason: "must not be blank"})
	}
	expiresInDays, hasExpires := argInt(args, "expires_in_days")
	if len(semantic) > 0 {
		return nil, invalidArgs(semantic...)
	}
	if action != "view" && action != "fetch_raw" {
		return nil, invalidArgs(validationIssue{Field: "action", Reason: "must be one of [\"view\",\"fetch_raw\"]"})
	}
	if resourceType != "project" && resourceType != "file" {
		return nil, invalidArgs(validationIssue{Field: "resource_type", Reason: "must be one of [\"project\",\"file\"]"})
	}

	// 1. 获取当前用户；HTTP 模式复用传输层 /auth/me 已验证的身份。
	userID := ""
	if call.User != nil {
		userID = call.User.UserID
	} else {
		user, te := p.center.getCurrentUser(ctx, call.PAT, call.RequestID)
		if te != nil {
			call.RequestID = te.RequestID
			return nil, te
		}
		call.RequestID = user.RequestID
		userID = user.UserID
	}
	normUser, ok := normalizeUUID(userID)
	if !ok || isZeroUUID(normUser) {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: call.RequestID}
	}

	// 2. 提交申请：resources 恰 1 项、subject 固定当前用户、action 仅 view/fetch_raw。
	body := map[string]any{
		"resources": []any{map[string]any{"type": resourceType, "id": resourceID}},
		"subject":   map[string]any{"type": "user", "id": normUser},
		"action":    action,
		"purpose":   purpose,
	}
	if hasExpires {
		body["expires_in_days"] = expiresInDays
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return nil, &toolError{Code: CodeInternalError, RequestID: call.RequestID}
	}
	res, err := p.center.do(ctx, call.PAT, call.RequestID, "/api/v1/grants/create", nil, rawBody)
	if err != nil {
		return nil, toolFailureUnreachable(call.RequestID)
	}
	if res.ReqID != "" {
		call.RequestID = res.ReqID
	}
	if res.Status != 200 && res.Status != 201 {
		te := toolFailureFromCenter(res, call.RequestID)
		call.RequestID = te.RequestID
		return nil, te
	}
	doc, err := decodeCenterObject(res.Body)
	if err != nil {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: call.RequestID}
	}
	out, te := p.projectGrant(doc, call.RequestID, resourceType, resourceID, normUser, action)
	if te != nil {
		call.RequestID = te.RequestID
		return nil, te
	}
	return out, nil
}

// projectGrant 校验中心返回的 Grant 与请求一致，并投影为 request_access 输出。
func (p *Processor) projectGrant(doc map[string]any, rid, resourceType, resourceID, userID, action string) (map[string]any, *toolError) {
	invalid := &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	resources, ok := doc["resources"].([]any)
	if !ok || len(resources) != 1 {
		return nil, invalid
	}
	item, ok := resources[0].(map[string]any)
	if !ok {
		return nil, invalid
	}
	itype, _ := item["type"].(string)
	iid, _ := item["id"].(string)
	normIID, ok := normalizeUUID(iid)
	if !ok || itype != resourceType || normIID != resourceID {
		return nil, invalid
	}
	subject, ok := doc["subject"].(map[string]any)
	if !ok {
		return nil, invalid
	}
	stype, _ := subject["type"].(string)
	sid, _ := subject["id"].(string)
	normSID, ok := normalizeUUID(sid)
	if !ok || stype != "user" || normSID != userID {
		return nil, invalid
	}
	grantAction, _ := doc["action"].(string)
	if grantAction != action {
		return nil, invalid
	}
	schema := p.outputSchema("feedstock_request_access")
	projected, err := projectToSchema(schema, doc)
	if err != nil {
		return nil, invalid
	}
	out, ok := projected.(map[string]any)
	if !ok {
		return nil, invalid
	}
	out["schema_version"] = "1"
	out["request_id"] = rid
	if issues := validateValueIssues(schema, out); len(issues) > 0 {
		return nil, invalid
	}
	return out, nil
}
