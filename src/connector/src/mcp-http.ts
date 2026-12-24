// HTTP loopback listener for the connector-hosted local MCP surface.
//
// The listener binds 127.0.0.1:<mcp_listen_port> with no TLS and serves only POST /mcp.
// Routing order: path /mcp (everything else is 404 resource.not_found) -> loopback peer ->
// Host allowlist -> method -> Origin -> media type/Accept/Content-Encoding -> size ->
// Authorization -> PAT file/compare -> body/JSON-RPC -> protocol version -> dispatch.
// The security checks from loopback onwards live in mcp.ts; this wrapper owns path routing,
// request IDs, problem responses and safe request logging.

import type { IncomingMessage, ServerResponse } from 'node:http';
import type { ConnectorConfig } from './config';
import { errorMeta, type Logger } from './logger';
import type { McpEndpoint } from './mcp';
import { ProblemError, buildProblem, sendProblem } from './problem';
import { requestIdFromRequest } from './request-id';

type MetaResponse = ServerResponse & { __problemCode?: string };

const MCP_PATH = '/mcp';

export interface McpHttpHandlerDeps {
  config: ConnectorConfig;
  endpoint: McpEndpoint;
  logger: Logger;
}

export type McpHttpHandler = (req: IncomingMessage, res: ServerResponse) => void;

export function createMcpHttpHandler(deps: McpHttpHandlerDeps): McpHttpHandler {
  const { endpoint, logger } = deps;

  return (req: IncomingMessage, res: ServerResponse) => {
    const startedAt = process.hrtime.bigint();
    const requestId = requestIdFromRequest(req);
    const method = req.method ?? 'GET';
    let pathname = '/';
    try {
      pathname = new URL(req.url ?? '/', 'http://connector.local').pathname;
    } catch {
      pathname = '/';
    }
    res.setHeader('X-Request-Id', requestId);

    res.on('finish', () => {
      const durationMs = Number(process.hrtime.bigint() - startedAt) / 1e6;
      const fields: Record<string, unknown> = {
        request_id: requestId,
        method,
        path: pathname,
        status: res.statusCode,
        duration_ms: Math.round(durationMs * 1000) / 1000,
      };
      const code = (res as MetaResponse).__problemCode;
      if (code !== undefined) fields.code = code;
      const level = res.statusCode >= 500 ? 'error' : res.statusCode >= 400 ? 'warn' : 'info';
      logger.log(level, 'request completed', fields);
    });

    const run = async (): Promise<void> => {
      // 1. Only the exact /mcp path is served on the local MCP HTTP listener.
      if (pathname !== MCP_PATH) {
        throw new ProblemError({
          status: 404,
          code: 'resource.not_found',
          detail: 'The requested resource was not found.',
        });
      }
      await endpoint.handle(req, res, requestId);
    };

    void run().catch((err: unknown) => {
      if (err instanceof ProblemError) {
        const problem = buildProblem(err, requestId);
        const metaRes = res as MetaResponse;
        metaRes.__problemCode = problem.code;
        sendProblem(res, problem, err.headers ?? {});
        return;
      }
      logger.error('MCP request failed', {
        request_id: requestId,
        method,
        path: pathname,
        ...errorMeta(err),
      });
      if (!res.headersSent) {
        const problem = buildProblem(
          new ProblemError({ status: 500, code: 'internal.error', detail: 'An internal error occurred.' }),
          requestId,
        );
        (res as MetaResponse).__problemCode = problem.code;
        sendProblem(res, problem);
      } else {
        res.destroy();
      }
    });
  };
}
