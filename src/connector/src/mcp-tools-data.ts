// Tool definitions for the connector-hosted local MCP surface.
// Keep in sync with spec/mcp/tools.json; src/connector/test/mcp-contract.test.ts enforces it.

import type { ToolDefinition } from './mcp-schema';

export const MCP_TOOLS: ToolDefinition[] = [
  {
    "name": "feedstock_search_projects",
    "title": "检索 feedstock 项目",
    "description": "检索当前用户可见的 feedstock 项目。提供 q 时按中心混合检索排序；省略 q（或 q 去空白后为空）时按项目更新时间倒序浏览。返回项目卡片与命中文件，保留连接器、路径、hash、更新时间、连接器在线状态、密级、可见性与访问状态等溯源字段，不返回原文。可见性、权限与访问状态完全由中心服务端裁决；不暴露 RRF 常数、候选深度、向量下限或权重等诊断参数。分页使用 page 与 top_k。MCP 不提供下载工具；需要原文时由调用方在本机执行 feedstock-connector-download。",
    "inputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "q": {
          "type": "string",
          "maxLength": 2048,
          "description": "自由文本查询（最多 2048 字符）。去首尾空白后为空时按未提供处理，此时按项目更新时间倒序浏览可见项目。"
        },
        "search_mode": {
          "type": "string",
          "enum": [
            "hybrid",
            "keyword",
            "semantic"
          ],
          "default": "hybrid",
          "description": "仅在 q 生效时使用；默认 hybrid。不暴露 rrf_k、candidate_k、向量下限或权重等诊断参数。"
        },
        "connector_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
          "description": "按来源连接器精确过滤。"
        },
        "tags": {
          "type": "array",
          "maxItems": 128,
          "items": {
            "type": "string",
            "minLength": 1,
            "maxLength": 64
          },
          "description": "业务标签 AND 过滤（每项 1..64 字符，不得含 NUL）；映射为重复的 tag 查询参数，重复值按首次出现去重。"
        },
        "classification": {
          "type": "string",
          "enum": [
            "L1",
            "L2"
          ],
          "description": "按文件密级过滤；项目内任一可见文件满足即命中。"
        },
        "project_name": {
          "type": "string",
          "minLength": 1,
          "maxLength": 200,
          "description": "按项目名称精确匹配。"
        },
        "path": {
          "type": "string",
          "minLength": 1,
          "maxLength": 4096,
          "description": "文件路径过滤（中心按包含匹配处理）。"
        },
        "updated_from": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
          "description": "项目更新时间下界（RFC 3339，含）。"
        },
        "updated_to": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
          "description": "项目更新时间上界（RFC 3339，含）。"
        },
        "access_status": {
          "type": "string",
          "enum": [
            "owner",
            "direct",
            "granted",
            "pending",
            "requestable"
          ],
          "description": "按当前用户对项目内文件的访问状态过滤。"
        },
        "top_k": {
          "type": "integer",
          "minimum": 1,
          "maximum": 200,
          "default": 10,
          "description": "单页返回项目数（1..200，默认 10）。page=1 时映射为中心 top_k；page>=2 时映射为中心 page_size。"
        },
        "page": {
          "type": "integer",
          "minimum": 1,
          "default": 1,
          "description": "页码（从 1 开始，默认 1）。page=1 时只发送 top_k；page>=2 时发送 page 与 page_size。"
        }
      }
    },
    "outputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "required": [
        "schema_version",
        "request_id",
        "items",
        "page",
        "page_size",
        "total"
      ],
      "properties": {
        "schema_version": {
          "type": "string",
          "const": "1"
        },
        "request_id": {
          "type": "string",
          "pattern": "^[A-Za-z0-9_.-]{1,128}$",
          "description": "本次工具调用/HTTP 请求的请求 ID，与中心/连接器 X-Request-Id 对应。"
        },
        "items": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": [
              "project_id",
              "connector_id",
              "connector_online",
              "project_name",
              "project_summary",
              "tags",
              "project_max_classification",
              "owner",
              "updated_at",
              "matched_files",
              "access_summary"
            ],
            "properties": {
              "project_id": {
                "type": "string",
                "format": "uuid",
                "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
                "description": "项目 ID；查看详情、申请访问或在本机执行 feedstock-connector-download 时使用。"
              },
              "connector_id": {
                "type": "string",
                "format": "uuid",
                "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
                "description": "来源连接器 ID（source id）。"
              },
              "connector_online": {
                "type": "boolean",
                "description": "连接器当前是否在线（freshness）。"
              },
              "project_name": {
                "type": "string",
                "minLength": 1,
                "maxLength": 200
              },
              "project_summary": {
                "type": "string",
                "minLength": 1,
                "maxLength": 4096
              },
              "tags": {
                "type": "array",
                "maxItems": 128,
                "items": {
                  "type": "string",
                  "minLength": 1,
                  "maxLength": 64
                }
              },
              "project_max_classification": {
                "type": "string",
                "enum": [
                  "L1",
                  "L2"
                ]
              },
              "owner": {
                "type": "object",
                "additionalProperties": false,
                "required": [
                  "user_id",
                  "display_name"
                ],
                "properties": {
                  "user_id": {
                    "type": "string",
                    "format": "uuid",
                    "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
                  },
                  "display_name": {
                    "type": "string",
                    "minLength": 1
                  }
                }
              },
              "updated_at": {
                "type": "string",
                "format": "date-time",
                "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
                "description": "项目描述符最近更新时间（freshness）。"
              },
              "matched_files": {
                "type": "array",
                "description": "提供 q 时为文件自身通道命中的可见文件；未提供 q 时为空数组。",
                "items": {
                  "type": "object",
                  "additionalProperties": false,
                  "required": [
                    "file_id",
                    "path",
                    "summary",
                    "content_hash",
                    "classification",
                    "discoverability",
                    "access_status",
                    "updated_at"
                  ],
                  "properties": {
                    "file_id": {
                      "type": "string",
                      "format": "uuid",
                      "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
                      "description": "文件 ID；查看项目详情、申请访问或在本机执行 feedstock-connector-download 时与 project_id 一起使用。"
                    },
                    "path": {
                      "type": "string",
                      "minLength": 1,
                      "maxLength": 4096,
                      "description": "文件在项目内的定位路径（locator）。"
                    },
                    "summary": {
                      "type": "string",
                      "minLength": 1,
                      "maxLength": 4096
                    },
                    "content_hash": {
                      "type": "string",
                      "pattern": "^[a-f0-9]{64}$",
                      "description": "当前文件版本的 SHA-256 十六进制摘要。"
                    },
                    "classification": {
                      "type": "string",
                      "enum": [
                        "L1",
                        "L2"
                      ]
                    },
                    "discoverability": {
                      "type": "string",
                      "enum": [
                        "public",
                        "restricted",
                        "hidden"
                      ]
                    },
                    "snippet": {
                      "type": "string",
                      "maxLength": 2048
                    },
                    "access_status": {
                      "type": "string",
                      "enum": [
                        "owner",
                        "direct",
                        "granted",
                        "pending",
                        "requestable"
                      ],
                      "description": "当前用户对该文件的访问状态，由中心服务端计算。"
                    },
                    "updated_at": {
                      "type": "string",
                      "format": "date-time",
                      "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
                      "description": "文件描述符最近更新时间（freshness）。"
                    },
                    "matched_by": {
                      "type": "string",
                      "enum": [
                        "keyword",
                        "semantic",
                        "both"
                      ],
                      "description": "仅提供 q 时返回匹配来源；未提供 q 时不返回。"
                    }
                  }
                }
              },
              "access_summary": {
                "type": "string",
                "enum": [
                  "direct",
                  "partial",
                  "requestable"
                ],
                "description": "项目内可见文件的访问状态汇总。"
              }
            }
          }
        },
        "page": {
          "type": "integer",
          "minimum": 1
        },
        "page_size": {
          "type": "integer",
          "minimum": 1,
          "maximum": 200
        },
        "total": {
          "type": "integer",
          "minimum": 0
        }
      }
    },
    "annotations": {
      "readOnlyHint": true,
      "destructiveHint": false,
      "idempotentHint": true,
      "openWorldHint": true
    }
  },
  {
    "name": "feedstock_get_project",
    "title": "查看 feedstock 项目详情",
    "description": "按 project_id 返回当前用户可见的项目详情与可见文件列表，包含连接器、路径、hash、更新时间、连接器在线状态、密级、可见性与访问状态。项目或文件不可见时按中心规则返回 resource.not_found，不泄露其存在性；权限与访问状态由中心服务端裁决。本工具不返回原文，也不下载文件；需要原文时由调用方在本机执行 feedstock-connector-download。",
    "inputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "required": [
        "project_id"
      ],
      "properties": {
        "project_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
          "description": "要查看的项目 ID。"
        }
      }
    },
    "outputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "required": [
        "schema_version",
        "request_id",
        "project_id",
        "connector_id",
        "project_name",
        "project_summary",
        "tags",
        "project_max_classification",
        "owner",
        "discoverability",
        "updated_at",
        "connector_online",
        "files"
      ],
      "properties": {
        "schema_version": {
          "type": "string",
          "const": "1"
        },
        "request_id": {
          "type": "string",
          "pattern": "^[A-Za-z0-9_.-]{1,128}$",
          "description": "本次工具调用/HTTP 请求的请求 ID，与中心/连接器 X-Request-Id 对应。"
        },
        "project_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
        },
        "connector_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
          "description": "来源连接器 ID（source id）。"
        },
        "project_name": {
          "type": "string",
          "minLength": 1,
          "maxLength": 200
        },
        "project_summary": {
          "type": "string",
          "minLength": 1,
          "maxLength": 4096
        },
        "tags": {
          "type": "array",
          "maxItems": 128,
          "items": {
            "type": "string",
            "minLength": 1,
            "maxLength": 64
          }
        },
        "project_max_classification": {
          "type": "string",
          "enum": [
            "L1",
            "L2"
          ]
        },
        "owner": {
          "type": "object",
          "additionalProperties": false,
          "required": [
            "user_id",
            "display_name"
          ],
          "properties": {
            "user_id": {
              "type": "string",
              "format": "uuid",
              "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
            },
            "display_name": {
              "type": "string",
              "minLength": 1
            }
          }
        },
        "discoverability": {
          "type": "string",
          "enum": [
            "public",
            "restricted",
            "hidden"
          ]
        },
        "updated_at": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
          "description": "项目描述符最近更新时间（freshness）。"
        },
        "connector_online": {
          "type": "boolean",
          "description": "连接器当前是否在线（freshness）。"
        },
        "files": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": [
              "file_id",
              "path",
              "summary",
              "content_hash",
              "classification",
              "discoverability",
              "access_status",
              "updated_at"
            ],
            "properties": {
              "file_id": {
                "type": "string",
                "format": "uuid",
                "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
                "description": "文件 ID；申请访问或在本机执行 feedstock-connector-download 时与 project_id 一起使用。"
              },
              "path": {
                "type": "string",
                "minLength": 1,
                "maxLength": 4096,
                "description": "文件在项目内的定位路径（locator）。"
              },
              "summary": {
                "type": "string",
                "minLength": 1,
                "maxLength": 4096
              },
              "content_hash": {
                "type": "string",
                "pattern": "^[a-f0-9]{64}$",
                "description": "当前文件版本的 SHA-256 十六进制摘要。"
              },
              "classification": {
                "type": "string",
                "enum": [
                  "L1",
                  "L2"
                ]
              },
              "discoverability": {
                "type": "string",
                "enum": [
                  "public",
                  "restricted",
                  "hidden"
                ]
              },
              "access_status": {
                "type": "string",
                "enum": [
                  "owner",
                  "direct",
                  "granted",
                  "pending",
                  "requestable"
                ],
                "description": "当前用户对该文件的访问状态，由中心服务端计算。"
              },
              "updated_at": {
                "type": "string",
                "format": "date-time",
                "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
                "description": "文件描述符最近更新时间（freshness）。"
              }
            }
          }
        }
      }
    },
    "annotations": {
      "readOnlyHint": true,
      "destructiveHint": false,
      "idempotentHint": true,
      "openWorldHint": true
    }
  },
  {
    "name": "feedstock_request_access",
    "title": "申请 feedstock 资源访问权限",
    "description": "以当前 PAT 所属用户身份，为项目或文件提交访问申请；action 仅允许 view 或 fetch_raw。受益人固定为当前用户，不支持代他人申请，也不暴露 manage_grants。服务端决定申请是否受理、L2 审批规则与可见性；成功时返回中心创建的授权记录（普通申请通常为 pending，需资源所有者审批）。expires_in_days 缺省由中心按 90 天处理。",
    "inputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "required": [
        "resource_type",
        "resource_id",
        "action",
        "purpose"
      ],
      "properties": {
        "resource_type": {
          "type": "string",
          "enum": [
            "project",
            "file"
          ],
          "description": "申请的资源类型；只能申请项目或单个文件。"
        },
        "resource_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
          "description": "资源类型对应的项目 ID 或文件 ID。"
        },
        "action": {
          "type": "string",
          "enum": [
            "view",
            "fetch_raw"
          ],
          "description": "申请的动作；仅 view 或 fetch_raw，不暴露 manage_grants。"
        },
        "purpose": {
          "type": "string",
          "minLength": 1,
          "maxLength": 1024,
          "description": "业务用途（1..1024 字符）；服务端会校验去空白后非空，并用于所有者审批。"
        },
        "expires_in_days": {
          "type": "integer",
          "minimum": 1,
          "maximum": 3650,
          "default": 90,
          "description": "申请的授权有效期（1..3650 天，默认 90）；是否批准与最终有效期由服务端决定。"
        }
      }
    },
    "outputSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "additionalProperties": false,
      "required": [
        "schema_version",
        "request_id",
        "grant_id",
        "resources",
        "subject",
        "action",
        "state",
        "purpose",
        "created_at"
      ],
      "properties": {
        "schema_version": {
          "type": "string",
          "const": "1"
        },
        "request_id": {
          "type": "string",
          "pattern": "^[A-Za-z0-9_.-]{1,128}$",
          "description": "本次工具调用/HTTP 请求的请求 ID，与中心/连接器 X-Request-Id 对应。"
        },
        "grant_id": {
          "type": "string",
          "format": "uuid",
          "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
        },
        "resources": {
          "type": "array",
          "minItems": 1,
          "maxItems": 1,
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": [
              "type",
              "id"
            ],
            "properties": {
              "type": {
                "type": "string",
                "enum": [
                  "project",
                  "file"
                ]
              },
              "id": {
                "type": "string",
                "format": "uuid",
                "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
              }
            }
          }
        },
        "subject": {
          "type": "object",
          "additionalProperties": false,
          "required": [
            "type",
            "id"
          ],
          "description": "受益人固定为当前 PAT 所属用户。",
          "properties": {
            "type": {
              "type": "string",
              "const": "user"
            },
            "id": {
              "type": "string",
              "format": "uuid",
              "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
            }
          }
        },
        "action": {
          "type": "string",
          "enum": [
            "view",
            "fetch_raw"
          ]
        },
        "state": {
          "type": "string",
          "enum": [
            "pending",
            "active",
            "rejected",
            "revoked",
            "expired"
          ],
          "description": "普通访问申请通常为 pending，需资源所有者审批；状态由服务端裁决。"
        },
        "purpose": {
          "type": "string",
          "minLength": 1,
          "maxLength": 1024
        },
        "created_at": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$"
        },
        "expires_at": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$",
          "description": "待审批记录的过期时间或生效授权的到期时间，由服务端返回。"
        },
        "decided_at": {
          "type": "string",
          "format": "date-time",
          "pattern": "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d{1,9})?(Z|[+-]\\d{2}:\\d{2})$"
        },
        "decided_by": {
          "type": "object",
          "additionalProperties": false,
          "required": [
            "user_id",
            "display_name"
          ],
          "properties": {
            "user_id": {
              "type": "string",
              "format": "uuid",
              "pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"
            },
            "display_name": {
              "type": "string",
              "minLength": 1
            }
          }
        }
      }
    },
    "annotations": {
      "readOnlyHint": false,
      "destructiveHint": false,
      "idempotentHint": false,
      "openWorldHint": true
    }
  }
];
