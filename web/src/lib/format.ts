// 展示层格式化与中文标签映射（不含业务裁决）。
import type {
  AccessStatus,
  AccessSummary,
  AuditActor,
  AuditDecision,
  AuditResource,
  Classification,
  Discoverability,
  GrantAction,
  GrantState,
  MatchedBy,
  SubjectRef,
  User,
  UserRef,
} from '../types';

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

/** ISO 时间 → 本地 `YYYY-MM-DD HH:mm`；空/非法显示 `—`。 */
export function formatDateTime(iso: string | undefined | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

/** 审计来源网络展示：仅展示 TCP 对端 IP（IPv4/IPv6，不展示端口）；缺省显示 —。 */
export function formatNetwork(network: { ip: string } | undefined | null): string {
  if (!network || !network.ip) return '—';
  return network.ip;
}

/** 与 formatDateTime 相同，但精确到秒（审计等需要秒级时间的场景）。 */
export function formatDateTimeSeconds(iso: string | undefined | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

export function formatDate(iso: string | undefined | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || !Number.isFinite(bytes) || bytes < 0) return '—';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = bytes / 1024;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${value.toFixed(1)} ${units[idx]}`;
}

export function formatPercent(used: number | undefined | null, capacity: number | undefined | null): string {
  if (used === undefined || used === null || capacity === undefined || capacity === null || capacity <= 0) {
    return '—';
  }
  const pct = Math.max(0, Math.min(100, Math.round((used / capacity) * 100)));
  return `${pct}%`;
}

export function truncate(text: string, max: number): string {
  if (text.length <= max) return text;
  return `${text.slice(0, max)}…`;
}

export function accessStatusLabel(status: AccessStatus): string {
  switch (status) {
    case 'owner':
      return '所有者';
    case 'direct':
      return '可直接获取';
    case 'granted':
      return '已授权';
    case 'pending':
      return '审批中';
    case 'requestable':
      return '需申请';
  }
}

export function accessSummaryLabel(summary: AccessSummary): string {
  switch (summary) {
    case 'direct':
      return '可直接获取';
    case 'partial':
      return '部分可获取';
    case 'requestable':
      return '需申请';
  }
}

export function classificationTitle(classification: Classification): string {
  return classification === 'L1' ? 'L1（低密级，原文可直接获取）' : 'L2（高密级，原文需授权）';
}

export function discoverabilityLabel(value: Discoverability): string {
  switch (value) {
    case 'public':
      return '公开';
    case 'restricted':
      return '受限';
    case 'hidden':
      return '隐藏';
  }
}

export function grantStateLabel(state: GrantState): string {
  switch (state) {
    case 'pending':
      return '待审批';
    case 'active':
      return '生效中';
    case 'rejected':
      return '已拒绝';
    case 'revoked':
      return '已撤销';
    case 'expired':
      return '已过期';
  }
}

export function grantActionLabel(action: GrantAction): string {
  switch (action) {
    case 'view':
      return '查看描述符';
    case 'fetch_raw':
      return '获取原文';
    case 'manage_grants':
      return '管理授权';
  }
}

export function decisionLabel(decision: AuditDecision): string {
  switch (decision) {
    case 'allow':
      return '允许';
    case 'deny':
      return '拒绝';
    case 'pending':
      return '待处理';
    case 'recorded':
      return '已记录';
    case 'expired':
      return '已过期';
  }
}

export function matchedByLabel(value: MatchedBy): string {
  switch (value) {
    case 'keyword':
      return '关键词命中';
    case 'semantic':
      return '语义命中';
    case 'both':
      return '关键词+语义';
  }
}

const AUDIT_ACTION_LABELS: Record<string, string> = {
  'auth.login': '登录',
  'auth.logout': '退出登录',
  'auth.password_change': '修改密码',
  'user.create': '创建用户',
  'user.update': '修改用户',
  'user.disable': '停用用户',
  'user.enable': '启用用户',
  'user.password_reset': '重置用户密码',
  'group.create': '创建用户组',
  'group.update': '修改用户组',
  'group.member_add': '添加组成员',
  'group.member_remove': '移除组成员',
  'pat.create': '创建 PAT',
  'pat.revoke': '撤销 PAT',
  'connector.create': '创建连接器',
  'connector.credential_reset': '重置连接器凭据',
  'connector.credential_revoke': '撤销连接器凭据',
  'ingest.submit': '接入提交',
  'search.execute': '执行检索',
  'project.view': '查看项目',
  'file.view': '查看文件',
  'project.update': '修改项目',
  'project.delete': '删除项目',
  'file.update': '修改文件',
  'ticket.issue': '签发取数凭证',
  'ticket.redeem': '核销取数凭证',
  'grant.request': '申请访问',
  'grant.create': '发起授权',
  'grant.approve': '批准授权',
  'grant.reject': '拒绝申请',
  'grant.revoke': '撤销授权',
  'grant.expire': '授权过期',
};

export function auditActionLabel(action: string): string {
  return AUDIT_ACTION_LABELS[action] ?? action;
}

export const AUDIT_ACTIONS: string[] = Object.keys(AUDIT_ACTION_LABELS);

export const RESOURCE_TYPES = [
  'session',
  'user',
  'group',
  'pat',
  'connector',
  'project',
  'file',
  'catalog',
  'grant',
  'ticket',
] as const;

export function resourceTypeLabel(type: string): string {
  switch (type) {
    case 'session':
      return '会话';
    case 'user':
      return '用户';
    case 'group':
      return '用户组';
    case 'pat':
      return 'PAT';
    case 'connector':
      return '连接器';
    case 'project':
      return '项目';
    case 'file':
      return '文件';
    case 'catalog':
      return '目录';
    case 'grant':
      return '授权';
    case 'ticket':
      return '取数凭证';
    case 'system':
      return '系统';
    default:
      return type || '—';
  }
}

export function actorTypeLabel(type: string): string {
  switch (type) {
    case 'user':
      return '用户';
    case 'connector':
      return '连接器';
    case 'system':
      return '系统';
    default:
      return type || '—';
  }
}

export function matchedByTooltip(value: MatchedBy | undefined): string {
  return value ? matchedByLabel(value) : '';
}

/**
 * 访问状态：优先服务端 `access_status`（契约补充字段）；缺失时按 owner / L1 做安全降级。
 * 降级不会把未授权 L2 误判为可下载，也不会把 L1 误判为需申请。
 */
export function effectiveAccessStatus(
  file: { access_status?: AccessStatus; classification: Classification },
  meId: string | undefined | null,
  ownerId: string | undefined | null,
): AccessStatus {
  if (file.access_status) return file.access_status;
  if (meId && ownerId && meId === ownerId) return 'owner';
  if (file.classification === 'L1') return 'direct';
  return 'requestable';
}

/** 是否为系统管理员：优先 `is_admin`；字段缺失时仅对预置 admin 用户名降级。 */
export function isAdminUser(user: Pick<User, 'is_admin' | 'username'> | null | undefined): boolean {
  if (!user) return false;
  if (typeof user.is_admin === 'boolean') return user.is_admin;
  return user.username === 'admin';
}

export const UNRESOLVED_USER_LABEL = '用户（未解析）';
export const UNRESOLVED_GROUP_LABEL = '用户组（未解析）';
export const UNNAMED_CONNECTOR_LABEL = '未命名连接器';

/** 已知用户显示“显示名（用户名）”；缺失显示“@用户名”或未解析占位，不显示 UUID。 */
export function userIdentityLabel(user: Pick<User, 'display_name' | 'username'> | undefined | null): string {
  if (!user) return UNRESOLVED_USER_LABEL;
  const display = user.display_name?.trim();
  const username = user.username?.trim();
  if (display && username && display !== username) return `${display}（${username}）`;
  if (display) return display;
  if (username) return `@${username}`;
  return UNRESOLVED_USER_LABEL;
}

export function resolveUserLabel(
  users: Map<string, Pick<User, 'user_id' | 'username' | 'display_name'>>,
  userId: string,
): string {
  return userIdentityLabel(users.get(userId));
}

export function resolveGroupLabel(
  groups: Map<string, { group_id: string; name: string }>,
  groupId: string,
): string {
  const found = groups.get(groupId);
  return found?.name?.trim() || UNRESOLVED_GROUP_LABEL;
}

export interface SubjectDisplay {
  kind: 'user' | 'group';
  name: string;
  /** 技术详情/tooltip 用的原始引用（含 UUID）；不作为主区域文本展示。 */
  raw: string;
  /** 未能解析到名称时为 true（主文本为“用户（未解析）/用户组（未解析）”）。 */
  unresolved: boolean;
}

export type SubjectDisplayInput = SubjectRef & { display_name?: string; username?: string };

/**
 * 主体显示：优先服务端按可见性补充的 display_name/username，其次本地目录，最后未解析占位。
 * 主区域绝不回退为完整 UUID；原始 ID 仅放在 raw 供 title/技术详情使用。
 */
export function subjectDisplay(
  subject: SubjectDisplayInput,
  users?: Map<string, Pick<User, 'user_id' | 'username' | 'display_name'>>,
  groups?: Map<string, { group_id: string; name: string }>,
): SubjectDisplay {
  if (subject.type === 'group') {
    const display = subject.display_name?.trim();
    const known = groups?.get(subject.id)?.name?.trim();
    const name = display || known || UNRESOLVED_GROUP_LABEL;
    return { kind: 'group', name, raw: `用户组 ${subject.id}`, unresolved: !display && !known };
  }
  const display = subject.display_name?.trim();
  const username = subject.username?.trim();
  if (display || username) {
    const name =
      display && username && display !== username
        ? `${display}（${username}）`
        : display || `@${username}`;
    return { kind: 'user', name, raw: `用户 ${subject.id}`, unresolved: false };
  }
  const known = users?.get(subject.id);
  const name = userIdentityLabel(known);
  return { kind: 'user', name, raw: `用户 ${subject.id}`, unresolved: !known };
}

/** 连接器人读名称：无名称时回退“未命名连接器”。 */
export function connectorDisplayName(name: string | undefined | null): string {
  const value = name?.trim();
  return value || UNNAMED_CONNECTOR_LABEL;
}

/** 连接器主标签：名称 +（所有者显示名）；无名称时仍显示所有者以便辨识。 */
export function connectorLabel(
  name: string | undefined | null,
  owner?: Pick<UserRef, 'display_name'> | null,
): string {
  const base = connectorDisplayName(name);
  const ownerName = owner?.display_name?.trim();
  return ownerName ? `${base}（${ownerName}）` : base;
}

export interface AuditActorDisplay {
  kindLabel: string;
  name: string;
  /** user actor 的用户名；已知时供主列次要信息与测试定位。 */
  username?: string;
  raw: string;
  unresolved: boolean;
}

/** 审计操作者主列名称：优先 display_name/connector_name，缺失不显示 UUID。 */
export function auditActorDisplay(actor: AuditActor): AuditActorDisplay {
  const kindLabel = actorTypeLabel(actor.type);
  if (actor.type === 'system') {
    return { kindLabel, name: '系统', raw: actor.id, unresolved: false };
  }
  if (actor.type === 'connector') {
    const name = actor.connector_name?.trim();
    return { kindLabel, name: name || '连接器（未解析）', raw: actor.id, unresolved: !name };
  }
  if (actor.type === 'user') {
    const display = actor.display_name?.trim();
    const username = actor.username?.trim();
    return {
      kindLabel,
      name: display || username || UNRESOLVED_USER_LABEL,
      username: username || undefined,
      raw: actor.id,
      unresolved: !display && !username,
    };
  }
  return { kindLabel, name: `${kindLabel}（未解析）`, raw: actor.id, unresolved: true };
}

export interface AuditResourceDisplay {
  typeLabel: string;
  label: string;
  rawId?: string;
  unresolved: boolean;
}

/** 审计资源主列名称：优先服务端显示名/项目名/路径/组名/连接器名，缺失不显示 UUID。 */
export function auditResourceDisplay(resource: AuditResource): AuditResourceDisplay {
  const typeLabel = resourceTypeLabel(resource.type);
  const display = resource.display_name?.trim();
  const rawId = resource.id?.trim() || resource.project_id?.trim() || resource.connector_id?.trim() || undefined;
  switch (resource.type) {
    case 'group': {
      const name = resource.group_name?.trim() || display;
      return { typeLabel, label: name ? `组名：${name}` : UNRESOLVED_GROUP_LABEL, rawId, unresolved: !name };
    }
    case 'project': {
      const name = resource.project_name?.trim() || display;
      return { typeLabel, label: name ? `项目：${name}` : '项目（当前不可见）', rawId, unresolved: !name };
    }
    case 'file': {
      const path = resource.path?.trim();
      const projectName = resource.project_name?.trim();
      if (path) {
        return { typeLabel, label: projectName ? `${projectName} / ${path}` : path, rawId, unresolved: false };
      }
      if (display) return { typeLabel, label: display, rawId, unresolved: false };
      return { typeLabel, label: '文件（当前不可见）', rawId, unresolved: true };
    }
    case 'connector': {
      const name = resource.connector_name?.trim() || display;
      return { typeLabel, label: name ? `连接器：${name}` : '连接器（未解析）', rawId, unresolved: !name };
    }
    case 'user':
      return { typeLabel, label: display ? `用户：${display}` : UNRESOLVED_USER_LABEL, rawId, unresolved: !display };
    case 'pat':
      return { typeLabel, label: display ? `PAT：${display}` : 'PAT（未解析）', rawId, unresolved: !display };
    default:
      if (display) return { typeLabel, label: display, rawId, unresolved: false };
      return { typeLabel, label: `${typeLabel}（未解析）`, rawId, unresolved: true };
  }
}
