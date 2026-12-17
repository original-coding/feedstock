// 展示层格式化与中文标签映射（不含业务裁决）。
import type {
  AccessStatus,
  AccessSummary,
  AuditDecision,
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

/** 审计来源网络展示：IPv4:port / [IPv6]:port；缺省显示 —。 */
export function formatNetwork(network: { ip: string; port?: number } | undefined | null): string {
  if (!network || !network.ip) return '—';
  const ip = network.ip.includes(':') ? `[${network.ip}]` : network.ip;
  return network.port ? `${ip}:${network.port}` : ip;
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

export function shortId(id: string | undefined | null, length = 8): string {
  if (!id) return '—';
  return id.length > length ? id.slice(0, length) : id;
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

export function resolveUserLabel(
  users: Map<string, Pick<User, 'user_id' | 'username' | 'display_name'>>,
  userId: string,
): string {
  const found = users.get(userId);
  if (found) return `${found.display_name}（${found.username}）`;
  return `用户 ${userId}`;
}

export function resolveGroupLabel(
  groups: Map<string, { group_id: string; name: string }>,
  groupId: string,
): string {
  const found = groups.get(groupId);
  if (found) return found.name;
  return `用户组 ${groupId}`;
}

export interface SubjectDisplay {
  kind: 'user' | 'group';
  name: string;
  raw: string;
}

export function subjectDisplay(
  subject: SubjectRef,
  users: Map<string, Pick<User, 'user_id' | 'username' | 'display_name'>>,
  groups: Map<string, { group_id: string; name: string }>,
): SubjectDisplay {
  if (subject.type === 'group') {
    return { kind: 'group', name: resolveGroupLabel(groups, subject.id), raw: `用户组 ${subject.id}` };
  }
  return { kind: 'user', name: resolveUserLabel(users, subject.id), raw: `用户 ${subject.id}` };
}

export function ownerDisplay(owner: UserRef | undefined | null): string {
  if (!owner) return '—';
  return `${owner.display_name}（${shortId(owner.user_id, 8)}）`;
}
