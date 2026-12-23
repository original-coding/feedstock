// Execution of the three local MCP tools: search, project detail and access request.
// Each tool maps validated arguments onto existing center APIs and projects the
// response onto the contract output schema. Business decisions stay in the center.

import {
  toolFailureFromCenter,
  decodeCenterObject,
  parseUserResponse,
  type McpCenterClient,
  type McpCenterResponse,
} from './mcp-center';
import { toolInputSchema, toolOutputSchema, type ToolError } from './mcp-contract';
import {
  formatValidationIssues,
  normalizeDateTime,
  normalizeUuid,
  projectToSchema,
  rfc3339EpochNanos,
  validateSchemaValue,
  type ValidationIssue,
} from './mcp-schema';

export interface ToolCallContext {
  pat: string;
  requestId: string;
  center: McpCenterClient;
  /** Aborted when the MCP client disconnects; in-flight center requests are cancelled. */
  signal?: AbortSignal;
}

export interface ToolExecutionResult {
  structured?: Record<string, unknown>;
  error?: ToolError;
  /** Effective request id (updated from center problem/header values). */
  requestId: string;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function invalidArgs(issues: ValidationIssue[], rid: string): ToolExecutionResult {
  return {
    error: { code: 'mcp.invalid_arguments', message: formatValidationIssues(issues), request_id: rid },
    requestId: rid,
  };
}

function invalidResponse(rid: string): ToolExecutionResult {
  return { error: { code: 'mcp.center_invalid_response', request_id: rid }, requestId: rid };
}

function unreachable(rid: string): ToolExecutionResult {
  return { error: { code: 'mcp.center_unreachable', request_id: rid }, requestId: rid };
}

function centerFailure(rid: string, res: McpCenterResponse): ToolExecutionResult {
  const error = toolFailureFromCenter(res, rid);
  const effective = error.request_id ?? rid;
  return { error: { ...error, request_id: effective }, requestId: effective };
}

/**
 * Project a center document onto the tool output schema, add schema_version/request_id
 * where the tool owns them, and validate the final output against the schema.
 */
function finishOutput(
  tool: string,
  doc: Record<string, unknown>,
  rid: string,
  addSchemaVersion: boolean,
): ToolExecutionResult {
  const schema = toolOutputSchema(tool);
  if (schema === undefined) return { error: { code: 'mcp.internal_error', request_id: rid }, requestId: rid };
  let projected: unknown;
  try {
    projected = projectToSchema(schema, doc);
  } catch {
    return invalidResponse(rid);
  }
  if (!isPlainObject(projected)) return invalidResponse(rid);
  const out: Record<string, unknown> = { ...projected };
  if (addSchemaVersion) out.schema_version = '1';
  out.request_id = rid;
  if (validateSchemaValue(schema, out).length > 0) return invalidResponse(rid);
  return { structured: out, requestId: rid };
}

async function toolSearchProjects(
  args: Record<string, unknown>,
  ctx: ToolCallContext,
): Promise<ToolExecutionResult> {
  const schema = toolInputSchema('feedstock_search_projects');
  if (schema === undefined) return { error: { code: 'mcp.internal_error', request_id: ctx.requestId }, requestId: ctx.requestId };
  const issues = validateSchemaValue(schema, args);
  if (issues.length > 0) return invalidArgs(issues, ctx.requestId);

  const semantic: ValidationIssue[] = [];
  const q = typeof args.q === 'string' ? args.q.trim() : '';
  const searchMode = typeof args.search_mode === 'string' ? args.search_mode : 'hybrid';

  let connectorId: string | undefined;
  if (typeof args.connector_id === 'string') {
    const normalized = normalizeUuid(args.connector_id);
    if (normalized === undefined) semantic.push({ field: 'connector_id', reason: 'invalid UUID' });
    else connectorId = normalized;
  }

  const tags: string[] = [];
  if (Array.isArray(args.tags)) {
    const seen = new Set<string>();
    args.tags.forEach((rawTag, index) => {
      const tag = rawTag as string;
      if (tag.includes('\u0000')) {
        semantic.push({ field: `tags[${index}]`, reason: 'must not contain NUL' });
        return;
      }
      if (seen.has(tag)) return;
      seen.add(tag);
      tags.push(tag);
    });
  }

  let updatedFrom: string | undefined;
  let updatedTo: string | undefined;
  if (typeof args.updated_from === 'string') {
    updatedFrom = normalizeDateTime(args.updated_from);
    if (updatedFrom === undefined) semantic.push({ field: 'updated_from', reason: 'invalid date-time' });
  }
  if (typeof args.updated_to === 'string') {
    updatedTo = normalizeDateTime(args.updated_to);
    if (updatedTo === undefined) semantic.push({ field: 'updated_to', reason: 'invalid date-time' });
  }
  if (typeof args.updated_from === 'string' && typeof args.updated_to === 'string') {
    const fromNanos = rfc3339EpochNanos(args.updated_from);
    const toNanos = rfc3339EpochNanos(args.updated_to);
    if (fromNanos !== undefined && toNanos !== undefined && fromNanos > toNanos) {
      semantic.push({ field: 'updated_from', reason: 'must not be after updated_to' });
    }
  }
  if (semantic.length > 0) return invalidArgs(semantic, ctx.requestId);

  const topK = typeof args.top_k === 'number' ? args.top_k : 10;
  const page = typeof args.page === 'number' ? args.page : 1;

  const params = new URLSearchParams();
  if (q !== '') {
    params.set('q', q);
    params.set('search_mode', searchMode);
  }
  if (connectorId !== undefined) params.set('connector_id', connectorId);
  for (const tag of tags) params.append('tag', tag);
  if (typeof args.classification === 'string') params.set('classification', args.classification);
  if (typeof args.project_name === 'string') params.set('project_name', args.project_name);
  if (typeof args.path === 'string') params.set('path', args.path);
  if (updatedFrom !== undefined) params.set('updated_from', updatedFrom);
  if (updatedTo !== undefined) params.set('updated_to', updatedTo);
  if (typeof args.access_status === 'string') params.set('access_status', args.access_status);
  if (page >= 2) {
    params.set('page', String(page));
    params.set('page_size', String(topK));
  } else {
    params.set('top_k', String(topK));
  }

  let rid = ctx.requestId;
  let res: McpCenterResponse;
  try {
    res = await ctx.center.post(ctx.pat, '/api/v1/search', params, undefined, rid, ctx.signal);
  } catch {
    return unreachable(rid);
  }
  if (res.xRequestId !== undefined) rid = res.xRequestId;
  if (res.status !== 200) return centerFailure(rid, res);
  const doc = decodeCenterObject(res.body);
  if (doc === undefined || doc.schema_version !== '1') return invalidResponse(rid);
  return finishOutput('feedstock_search_projects', doc, rid, false);
}

async function toolGetProject(
  args: Record<string, unknown>,
  ctx: ToolCallContext,
): Promise<ToolExecutionResult> {
  const schema = toolInputSchema('feedstock_get_project');
  if (schema === undefined) return { error: { code: 'mcp.internal_error', request_id: ctx.requestId }, requestId: ctx.requestId };
  const issues = validateSchemaValue(schema, args);
  if (issues.length > 0) return invalidArgs(issues, ctx.requestId);

  const projectId = typeof args.project_id === 'string' ? normalizeUuid(args.project_id) : undefined;
  if (projectId === undefined) {
    return invalidArgs([{ field: 'project_id', reason: 'invalid UUID' }], ctx.requestId);
  }

  let rid = ctx.requestId;
  const query = new URLSearchParams();
  query.set('project_id', projectId);
  let res: McpCenterResponse;
  try {
    res = await ctx.center.post(ctx.pat, '/api/v1/projects/detail', query, undefined, rid, ctx.signal);
  } catch {
    return unreachable(rid);
  }
  if (res.xRequestId !== undefined) rid = res.xRequestId;
  if (res.status !== 200) return centerFailure(rid, res);
  const doc = decodeCenterObject(res.body);
  if (doc === undefined) return invalidResponse(rid);
  return finishOutput('feedstock_get_project', doc, rid, true);
}

function grantMatches(
  doc: Record<string, unknown>,
  resourceType: string,
  resourceId: string,
  userId: string,
  action: string,
): boolean {
  const resources = doc.resources;
  if (!Array.isArray(resources) || resources.length !== 1 || !isPlainObject(resources[0])) return false;
  const resource = resources[0];
  if (resource.type !== resourceType || typeof resource.id !== 'string') return false;
  if (normalizeUuid(resource.id) !== resourceId) return false;
  const subject = doc.subject;
  if (!isPlainObject(subject) || subject.type !== 'user' || typeof subject.id !== 'string') return false;
  if (normalizeUuid(subject.id) !== userId) return false;
  return doc.action === action;
}

async function toolRequestAccess(
  args: Record<string, unknown>,
  ctx: ToolCallContext,
): Promise<ToolExecutionResult> {
  const schema = toolInputSchema('feedstock_request_access');
  if (schema === undefined) return { error: { code: 'mcp.internal_error', request_id: ctx.requestId }, requestId: ctx.requestId };
  const issues = validateSchemaValue(schema, args);
  if (issues.length > 0) return invalidArgs(issues, ctx.requestId);

  const semantic: ValidationIssue[] = [];
  const resourceType = args.resource_type as string;
  const action = args.action as string;
  const resourceId = typeof args.resource_id === 'string' ? normalizeUuid(args.resource_id) : undefined;
  if (resourceId === undefined) semantic.push({ field: 'resource_id', reason: 'invalid UUID' });
  const purpose = args.purpose as string;
  if (purpose.trim().length === 0) semantic.push({ field: 'purpose', reason: 'must not be blank' });
  if (semantic.length > 0 || resourceId === undefined) return invalidArgs(semantic, ctx.requestId);

  // 1. Resolve the current user; the endpoint itself does not authenticate against the center.
  let rid = ctx.requestId;
  let meRes: McpCenterResponse;
  try {
    meRes = await ctx.center.post(ctx.pat, '/api/v1/auth/me', undefined, undefined, rid, ctx.signal);
  } catch {
    return unreachable(rid);
  }
  if (meRes.xRequestId !== undefined) rid = meRes.xRequestId;
  if (meRes.status !== 200) return centerFailure(rid, meRes);
  const userId = parseUserResponse(meRes.body);
  if (userId === undefined) return invalidResponse(rid);

  // 2. Submit the grant request for the current user only.
  const body: Record<string, unknown> = {
    resources: [{ type: resourceType, id: resourceId }],
    subject: { type: 'user', id: userId },
    action,
    purpose,
  };
  if (typeof args.expires_in_days === 'number') body.expires_in_days = args.expires_in_days;

  let res: McpCenterResponse;
  try {
    res = await ctx.center.post(ctx.pat, '/api/v1/grants/create', undefined, body, rid, ctx.signal);
  } catch {
    return unreachable(rid);
  }
  if (res.xRequestId !== undefined) rid = res.xRequestId;
  if (res.status !== 200 && res.status !== 201) return centerFailure(rid, res);
  const doc = decodeCenterObject(res.body);
  if (doc === undefined) return invalidResponse(rid);
  if (!grantMatches(doc, resourceType, resourceId, userId, action)) return invalidResponse(rid);
  return finishOutput('feedstock_request_access', doc, rid, true);
}

/** Execute one of the three contract tools; unknown tool names are rejected by the caller. */
export async function executeTool(
  name: string,
  args: Record<string, unknown>,
  ctx: ToolCallContext,
): Promise<ToolExecutionResult> {
  switch (name) {
    case 'feedstock_search_projects':
      return toolSearchProjects(args, ctx);
    case 'feedstock_get_project':
      return toolGetProject(args, ctx);
    case 'feedstock_request_access':
      return toolRequestAccess(args, ctx);
    default:
      return { error: { code: 'mcp.internal_error', request_id: ctx.requestId }, requestId: ctx.requestId };
  }
}
