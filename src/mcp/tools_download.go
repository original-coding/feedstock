package mcp

import "context"

// toolDownloadFile 实现 feedstock_download_file：
// 参数校验 → 项目详情（文件元数据/可见性/访问状态快照）→ 取 ticket → 直连连接器下载并落盘。
func (p *Processor) toolDownloadFile(ctx context.Context, args map[string]any, call *callContext) (map[string]any, *toolError) {
	var semantic []validationIssue
	fileID := ""
	if raw, ok := argString(args, "file_id"); ok {
		id, valid := normalizeUUID(raw)
		if !valid || isZeroUUID(id) {
			semantic = append(semantic, validationIssue{Field: "file_id", Reason: "invalid UUID"})
		} else {
			fileID = id
		}
	}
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

	// 1. 项目详情：取得文件元数据、连接器、密级/可见性/访问状态与在线状态快照。
	detail, te := p.fetchProjectDetail(ctx, call, projectID)
	if te != nil {
		return nil, te
	}
	files, _ := detail["files"].([]any)
	var fileMeta map[string]any
	for _, f := range files {
		m, ok := f.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["file_id"].(string)
		if norm, ok := normalizeUUID(id); ok && norm == fileID {
			fileMeta = m
			break
		}
	}
	if fileMeta == nil {
		// 文件不在当前用户可见文件列表中：本地返回与中心不可见一致的 resource.not_found。
		return nil, &toolError{
			Code:      "resource.not_found",
			Message:   "The resource does not exist or is not visible to the caller.",
			RequestID: call.RequestID,
		}
	}

	// 2. 取一次性 ticket（中心实时裁决可见性、L2 授权、连接器在线状态）。
	ticket, te := p.downloader.fetchTicket(ctx, call, fileID)
	if te != nil {
		return nil, te
	}

	// 3. 直连连接器下载并原子落盘；ticket 只发往连接器 Authorization 头。
	result, te := p.downloader.downloadAndStore(ctx, call, ticket, fileID, projectID, detail, fileMeta)
	if te != nil {
		return nil, te
	}
	p.logger.info("download_complete",
		"transport", call.Transport,
		"request_id", call.RequestID,
		"file_id", fileID,
		"project_id", projectID,
		"connector_id", stringField(detail, "connector_id"),
		"bytes", result["bytes"],
	)
	return result, nil
}
