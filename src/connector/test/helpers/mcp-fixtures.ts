// Synthetic center responses for local MCP tests. Shapes follow spec/mcp/tools.json
// output schemas and the center OpenAPI components; values are synthetic.

import { createHash } from 'node:crypto';

export const MCP_USER_ID = 'aaaaaaaa-1111-4111-8111-111111111111';
export const MCP_OTHER_USER_ID = '3b4c5d6e-7f80-491a-8b2c-3d4e5f6a7b8c';
export const MCP_PROJECT_ID = '0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01';
export const MCP_OTHER_PROJECT_ID = '1c7a4d3f-6a1b-4e2f-8b88-3d9e2e5c7f02';
export const MCP_FILE_ID = '9c8b7a65-4321-4fed-8cba-0123456789ab';
export const MCP_OTHER_FILE_ID = '8b7a6954-3210-4edc-9ba0-123456789abc';
export const MCP_CONNECTOR_ID = '6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d';
export const MCP_OWNER_ID = '1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b';
export const MCP_GRANT_ID = '4d3c2b1a-0f9e-4d8c-9b7a-6f5e4d3c2b1a';
export const MCP_UPDATED_AT = '2026-12-18T08:30:00Z';
export const MCP_EXPIRES_AT = '2026-12-25T08:30:00Z';
export const MCP_DEFAULT_CONTENT = '2026 年度经营分析报告（合成测试数据）\n';
export const MCP_DEFAULT_HASH = createHash('sha256').update(MCP_DEFAULT_CONTENT).digest('hex');

export function sha256Hex(value: string | Buffer): string {
  return createHash('sha256').update(value).digest('hex');
}

export function mcpOwner(userId = MCP_OWNER_ID, displayName = '数据所有者'): Record<string, unknown> {
  return { user_id: userId, display_name: displayName };
}

export function mcpUser(userId = MCP_USER_ID): Record<string, unknown> {
  return {
    user_id: userId,
    username: 'tester',
    display_name: '测试用户',
    enabled: true,
    is_admin: false,
    created_at: '2026-12-18T00:00:00Z',
  };
}

export interface McpFileOptions {
  fileId?: string;
  path?: string;
  summary?: string;
  contentHash?: string;
  classification?: string;
  discoverability?: string;
  accessStatus?: string;
  updatedAt?: string;
  matchedBy?: string;
  extra?: Record<string, unknown>;
}

export function mcpFile(options: McpFileOptions = {}): Record<string, unknown> {
  const file: Record<string, unknown> = {
    file_id: options.fileId ?? MCP_FILE_ID,
    path: options.path ?? 'reports/2026/annual-report.md',
    summary: options.summary ?? '2026 年度经营分析报告（合成测试数据）',
    content_hash: options.contentHash ?? MCP_DEFAULT_HASH,
    classification: options.classification ?? 'L1',
    discoverability: options.discoverability ?? 'public',
    access_status: options.accessStatus ?? 'direct',
    updated_at: options.updatedAt ?? MCP_UPDATED_AT,
  };
  if (options.matchedBy !== undefined) file.matched_by = options.matchedBy;
  if (options.extra) Object.assign(file, options.extra);
  return file;
}

export function mcpMatchedFile(options: McpFileOptions = {}): Record<string, unknown> {
  return mcpFile({ matchedBy: 'keyword', ...options });
}

export interface McpCardOptions {
  projectId?: string;
  connectorId?: string;
  connectorOnline?: boolean;
  projectName?: string;
  projectSummary?: string;
  tags?: string[];
  projectMaxClassification?: string;
  owner?: Record<string, unknown>;
  updatedAt?: string;
  matchedFiles?: Record<string, unknown>[];
  accessSummary?: string;
  extra?: Record<string, unknown>;
}

export function mcpProjectCard(options: McpCardOptions = {}): Record<string, unknown> {
  const card: Record<string, unknown> = {
    project_id: options.projectId ?? MCP_PROJECT_ID,
    connector_id: options.connectorId ?? MCP_CONNECTOR_ID,
    connector_online: options.connectorOnline ?? true,
    project_name: options.projectName ?? '2026 年度经营分析',
    project_summary: options.projectSummary ?? '年度经营分析相关的报告与会议材料（合成测试数据）。',
    tags: options.tags ?? ['年度报告', '财务'],
    project_max_classification: options.projectMaxClassification ?? 'L1',
    owner: options.owner ?? mcpOwner(),
    updated_at: options.updatedAt ?? MCP_UPDATED_AT,
    matched_files: options.matchedFiles ?? [],
    access_summary: options.accessSummary ?? 'direct',
  };
  if (options.extra) Object.assign(card, options.extra);
  return card;
}

export interface McpSearchPageOptions {
  items?: Record<string, unknown>[];
  page?: number;
  pageSize?: number;
  total?: number;
  extra?: Record<string, unknown>;
}

export function mcpSearchPage(options: McpSearchPageOptions = {}): Record<string, unknown> {
  const items = options.items ?? [mcpProjectCard({ matchedFiles: [mcpMatchedFile()] })];
  const page: Record<string, unknown> = {
    schema_version: '1',
    items,
    page: options.page ?? 1,
    page_size: options.pageSize ?? 10,
    total: options.total ?? items.length,
  };
  if (options.extra) Object.assign(page, options.extra);
  return page;
}

export interface McpDetailOptions {
  projectId?: string;
  connectorId?: string;
  projectName?: string;
  projectSummary?: string;
  tags?: string[];
  projectMaxClassification?: string;
  owner?: Record<string, unknown>;
  discoverability?: string;
  updatedAt?: string;
  connectorOnline?: boolean;
  files?: Record<string, unknown>[];
  extra?: Record<string, unknown>;
}

export function mcpProjectDetail(options: McpDetailOptions = {}): Record<string, unknown> {
  const detail: Record<string, unknown> = {
    project_id: options.projectId ?? MCP_PROJECT_ID,
    connector_id: options.connectorId ?? MCP_CONNECTOR_ID,
    project_name: options.projectName ?? '2026 年度经营分析',
    project_summary: options.projectSummary ?? '年度经营分析相关的报告与会议材料（合成测试数据）。',
    tags: options.tags ?? ['年度报告', '财务'],
    project_max_classification: options.projectMaxClassification ?? 'L1',
    owner: options.owner ?? mcpOwner(),
    discoverability: options.discoverability ?? 'public',
    updated_at: options.updatedAt ?? MCP_UPDATED_AT,
    connector_online: options.connectorOnline ?? true,
    files: options.files ?? [mcpFile()],
  };
  if (options.extra) Object.assign(detail, options.extra);
  return detail;
}

export interface McpGrantOptions {
  grantId?: string;
  resourceType?: string;
  resourceId?: string;
  subjectId?: string;
  action?: string;
  state?: string;
  purpose?: string;
  createdAt?: string;
  expiresAt?: string | null;
  extra?: Record<string, unknown>;
}

export function mcpGrant(options: McpGrantOptions = {}): Record<string, unknown> {
  const grant: Record<string, unknown> = {
    grant_id: options.grantId ?? MCP_GRANT_ID,
    resources: [{ type: options.resourceType ?? 'file', id: options.resourceId ?? MCP_FILE_ID }],
    subject: { type: 'user', id: options.subjectId ?? MCP_USER_ID },
    action: options.action ?? 'fetch_raw',
    state: options.state ?? 'pending',
    purpose: options.purpose ?? '复盘重点客户案例，准备分享材料',
    created_at: options.createdAt ?? MCP_UPDATED_AT,
  };
  if (options.expiresAt !== null) grant.expires_at = options.expiresAt ?? MCP_EXPIRES_AT;
  if (options.extra) Object.assign(grant, options.extra);
  return grant;
}
