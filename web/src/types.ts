// 与 spec/openapi/center-v1.yaml、spec/schemas/search-result.json 对齐的响应/请求类型。
// 注意：`User.is_admin` 与 `FileDetail.access_status` 为 MVP 实现期契约补充字段（见 notes 第 2 节），
// 标为可选以兼容尚未返回字段的旧后端，界面通过 helper 做安全降级。

export type Classification = 'L1' | 'L2';
export type Discoverability = 'public' | 'restricted' | 'hidden';
export type AccessStatus = 'owner' | 'direct' | 'granted' | 'pending' | 'requestable';
export type AccessSummary = 'direct' | 'partial' | 'requestable';
export type GrantAction = 'view' | 'fetch_raw' | 'manage_grants';
export type GrantState = 'pending' | 'active' | 'rejected' | 'revoked' | 'expired';
export type AuditDecision = 'allow' | 'deny' | 'pending' | 'recorded' | 'expired';
export type SearchMode = 'hybrid' | 'keyword' | 'semantic';
export type MatchedBy = 'keyword' | 'semantic' | 'both';
export type ResourceType = 'project' | 'file';
export type SubjectType = 'user' | 'group';

export interface UserRef {
  user_id: string;
  display_name: string;
}

export interface User {
  user_id: string;
  username: string;
  display_name: string;
  enabled: boolean;
  created_at: string;
  /** 契约补充字段：是否系统管理员。 */
  is_admin?: boolean;
}

export interface LoginResponse {
  password_change_required: boolean;
  user: User;
}

export interface TokenResponse {
  access_token: string;
  token_type: 'Bearer';
  expires_in: number;
}

export interface Pat {
  pat_id: string;
  name: string;
  created_at: string;
  expires_at: string;
  last_used_at?: string;
}

export interface PatCreateResponse {
  pat: Pat;
  token: string;
}

export interface Group {
  group_id: string;
  name: string;
  owner: UserRef;
  created_at: string;
}

export interface Connector {
  connector_id: string;
  /** 可选人读名称；旧连接器可能没有名称，界面回退“未命名连接器”。 */
  name?: string;
  owner: UserRef;
  online: boolean;
  fetch_url?: string;
  software_version?: string;
  disk_capacity_bytes?: number;
  disk_used_bytes?: number;
  last_seen_at?: string;
  created_at: string;
}

export interface ConnectorCreateResponse {
  connector: Connector;
  credential: string;
}

export interface ConnectorCredentialResetResponse {
  connector_id: string;
  credential: string;
}

export interface MatchedFile {
  file_id: string;
  path: string;
  summary: string;
  content_hash: string;
  classification: Classification;
  discoverability: Discoverability;
  /** 契约补充字段；缺失时界面按 owner/L1 降级（见 effectiveAccessStatus）。 */
  access_status?: AccessStatus;
  snippet?: string;
  updated_at: string;
  matched_by?: MatchedBy;
}

export interface ProjectCard {
  project_id: string;
  connector_id: string;
  /** 仅返回调用方可见项目所属连接器信息；无名称时省略。 */
  connector_name?: string;
  connector_owner?: UserRef;
  connector_online: boolean;
  project_name: string;
  project_summary: string;
  tags: string[];
  project_max_classification: Classification;
  owner: UserRef;
  updated_at: string;
  matched_files: MatchedFile[];
  access_summary: AccessSummary;
}

export interface SearchPage {
  schema_version: '1';
  items: ProjectCard[];
  page: number;
  page_size: number;
  total: number;
}

export interface FileDetail {
  file_id: string;
  path: string;
  summary: string;
  content_hash: string;
  classification: Classification;
  discoverability: Discoverability;
  updated_at: string;
  /** 契约补充字段；缺失时界面按 owner/L1 降级。 */
  access_status?: AccessStatus;
}

export interface ProjectDetail {
  project_id: string;
  connector_id: string;
  /** 仅返回调用方可见项目所属连接器信息；无名称时省略。 */
  connector_name?: string;
  connector_owner?: UserRef;
  project_name: string;
  project_summary: string;
  tags: string[];
  project_max_classification: Classification;
  owner: UserRef;
  discoverability: Discoverability;
  updated_at: string;
  connector_online: boolean;
  files: FileDetail[];
}

export interface ResourceRef {
  type: ResourceType;
  id: string;
}

export interface SubjectRef {
  type: SubjectType;
  id: string;
}

/** 授权响应中的资源视图：在请求引用之上按可见性补充名称/所属项目/密级/所有者。 */
export interface GrantResource extends ResourceRef {
  /** file 的所属项目；project 等于 id。资源可见时返回。 */
  project_id?: string;
  project_name?: string;
  file_path?: string;
  classification?: Classification;
  owner?: UserRef;
}

/** 授权响应中的主体视图：在请求引用之上按可见性补充显示名与用户名。 */
export interface GrantSubject extends SubjectRef {
  display_name?: string;
  /** 仅 user 主体。 */
  username?: string;
}

export interface Grant {
  grant_id: string;
  resources: GrantResource[];
  subject: GrantSubject;
  action: GrantAction;
  state: GrantState;
  purpose: string;
  created_at: string;
  expires_at?: string;
  decided_at?: string;
  decided_by?: UserRef;
  /** 发起人；用于区分“我发起的”与审批/受益关系。 */
  created_by?: UserRef;
  /** 申请有效期（天）。 */
  requested_days?: number;
}

export interface GrantCreateRequest {
  resources: ResourceRef[];
  subject: SubjectRef;
  action: GrantAction;
  purpose: string;
  expires_in_days?: number;
}

export interface Ticket {
  schema_version: '1';
  ticket: string;
  connector_url: string;
  expires_at: string;
  file_id: string;
  file_hash: string;
}

export interface AuditActor {
  type: 'user' | 'connector' | 'system' | string;
  id: string;
  /** 服务端按当前用户记录补充的操作者用户名（仅 user actor）。 */
  username?: string;
  /** 服务端按当前用户记录补充的操作者显示名（仅 user actor）。 */
  display_name?: string;
  /** 服务端按当前连接器记录补充的连接器名称（仅 connector actor，未命名时省略）。 */
  connector_name?: string;
}

export interface AuditNetwork {
  /** 请求的 TCP 对端 IP（服务端解析；不信任转发头；不记录端口）。 */
  ip: string;
}

export interface AuditResource {
  type: string;
  id?: string;
  connector_id?: string;
  project_id?: string;
  path?: string;
  /** 服务端按当前组记录补充的组名（仅 group 资源）。 */
  group_name?: string;
  /** 通用可读标签（项目名/文件名/组名/连接器名/PAT 名等）；资源不可见时省略。 */
  display_name?: string;
  /** project/file 资源可见时的项目名。 */
  project_name?: string;
  /** connector/project/file 资源可见时的连接器名。 */
  connector_name?: string;
}

export interface AuditEvent {
  schema_version?: '1';
  event_id: string;
  occurred_at: string;
  actor: AuditActor;
  action: string;
  /** 操作请求的来源网络（TCP 对端 IP）；后台/系统事件可能缺省。 */
  network?: AuditNetwork;
  resource: AuditResource;
  decision: AuditDecision;
  reason?: string;
  request_id: string;
}

export interface AuditPage {
  items: AuditEvent[];
  page: number;
  page_size: number;
  total: number;
}

export interface UserCreateResponse {
  user: User;
  initial_password: string;
}

export interface PasswordResetResponse {
  new_password: string;
}

/** 授权列表过滤条件（/grants/list）。 */
export interface GrantFilters {
  state?: GrantState;
  resource_type?: ResourceType;
  resource_id?: string;
  subject_type?: SubjectType;
  subject_id?: string;
  action?: GrantAction;
}

/** 搜索过滤条件（/search）。 */
export interface SearchFilters {
  q?: string;
  search_mode?: SearchMode;
  connector_id?: string;
  tag?: string[];
  classification?: Classification;
  project_name?: string;
  path?: string;
  updated_from?: string;
  updated_to?: string;
  access_status?: AccessStatus;
  page?: number;
  page_size?: number;
}

/** 审计查询过滤条件（/audit/query）。 */
export interface AuditFilters {
  action?: string;
  /** 主筛选：按操作者用户名精确过滤（人类可读）。 */
  actor_username?: string;
  /** 高级筛选：原始操作者 ID。 */
  actor_id?: string;
  resource_type?: string;
  resource_id?: string;
  decision?: AuditDecision;
  from?: string;
  to?: string;
  page?: number;
  page_size?: number;
}

export interface ProblemShape {
  type?: string;
  title?: string;
  status?: number;
  detail?: string;
  instance?: string;
  code?: string;
  request_id?: string;
  errors?: Array<{ field: string; message: string; code?: string }>;
}
