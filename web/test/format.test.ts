import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  accessStatusLabel,
  accessSummaryLabel,
  auditActionLabel,
  auditActorDisplay,
  auditResourceDisplay,
  classificationTitle,
  connectorDisplayName,
  connectorLabel,
  decisionLabel,
  discoverabilityLabel,
  effectiveAccessStatus,
  formatBytes,
  formatDateTime,
  formatDateTimeSeconds,
  formatNetwork,
  formatPercent,
  grantActionLabel,
  grantStateLabel,
  isAdminUser,
  matchedByLabel,
  resolveGroupLabel,
  resolveUserLabel,
  subjectDisplay,
  truncate,
} from '../src/lib/format';

test('formatDateTime 以本地时间显示 YYYY-MM-DD HH:mm，空/非法为 —', () => {
  const d = new Date(2026, 11, 15, 9, 5, 0);
  assert.equal(formatDateTime(d.toISOString()), '2026-12-15 09:05');
  assert.equal(formatDateTime(undefined), '—');
  assert.equal(formatDateTime(''), '—');
  assert.equal(formatDateTime('not-a-date'), '—');
});

test('formatDateTimeSeconds 以本地时间显示 YYYY-MM-DD HH:mm:ss，空/非法为 —', () => {
  const d = new Date(2026, 11, 15, 9, 5, 7);
  assert.equal(formatDateTimeSeconds(d.toISOString()), '2026-12-15 09:05:07');
  assert.equal(formatDateTimeSeconds('2026-12-15T09:05:07.987Z'), formatDateTimeSeconds('2026-12-15T09:05:07.000Z'));
  assert.equal(formatDateTimeSeconds(undefined), '—');
  assert.equal(formatDateTimeSeconds(''), '—');
  assert.equal(formatDateTimeSeconds('not-a-date'), '—');
});

test('formatNetwork 仅展示 IPv4/IPv6 地址，缺省为 —', () => {
  assert.equal(formatNetwork({ ip: '127.0.0.1' }), '127.0.0.1');
  assert.equal(formatNetwork({ ip: '10.0.0.8' }), '10.0.0.8');
  assert.equal(formatNetwork({ ip: '::1' }), '::1');
  assert.equal(formatNetwork(undefined), '—');
  assert.equal(formatNetwork(null), '—');
  assert.equal(formatNetwork({ ip: '' }), '—');
});

test('formatBytes / formatPercent 处理边界', () => {
  assert.equal(formatBytes(0), '0 B');
  assert.equal(formatBytes(1023), '1023 B');
  assert.equal(formatBytes(1024), '1.0 KB');
  assert.equal(formatBytes(1536), '1.5 KB');
  assert.equal(formatBytes(1024 * 1024), '1.0 MB');
  assert.equal(formatBytes(5 * 1024 ** 3), '5.0 GB');
  assert.equal(formatBytes(undefined), '—');
  assert.equal(formatBytes(-1), '—');
  assert.equal(formatPercent(50, 100), '50%');
  assert.equal(formatPercent(0, 0), '—');
  assert.equal(formatPercent(undefined, 100), '—');
  assert.equal(formatPercent(200, 100), '100%');
});

test('状态与动作标签映射为中文', () => {
  assert.equal(accessStatusLabel('owner'), '所有者');
  assert.equal(accessStatusLabel('direct'), '可直接获取');
  assert.equal(accessStatusLabel('granted'), '已授权');
  assert.equal(accessStatusLabel('pending'), '审批中');
  assert.equal(accessStatusLabel('requestable'), '需申请');
  assert.equal(accessSummaryLabel('direct'), '可直接获取');
  assert.equal(accessSummaryLabel('partial'), '部分可获取');
  assert.equal(accessSummaryLabel('requestable'), '需申请');
  assert.equal(discoverabilityLabel('public'), '公开');
  assert.equal(discoverabilityLabel('restricted'), '受限');
  assert.equal(discoverabilityLabel('hidden'), '隐藏');
  assert.equal(grantStateLabel('pending'), '待审批');
  assert.equal(grantStateLabel('active'), '生效中');
  assert.equal(grantStateLabel('rejected'), '已拒绝');
  assert.equal(grantStateLabel('revoked'), '已撤销');
  assert.equal(grantStateLabel('expired'), '已过期');
  assert.equal(grantActionLabel('view'), '查看描述符');
  assert.equal(grantActionLabel('fetch_raw'), '获取原文');
  assert.equal(grantActionLabel('manage_grants'), '管理授权');
  assert.equal(decisionLabel('allow'), '允许');
  assert.equal(decisionLabel('deny'), '拒绝');
  assert.equal(decisionLabel('pending'), '待处理');
  assert.equal(decisionLabel('recorded'), '已记录');
  assert.equal(decisionLabel('expired'), '已过期');
  assert.equal(matchedByLabel('keyword'), '关键词命中');
  assert.equal(matchedByLabel('semantic'), '语义命中');
  assert.equal(matchedByLabel('both'), '关键词+语义');
  assert.equal(classificationTitle('L1'), 'L1（低密级，原文可直接获取）');
  assert.equal(classificationTitle('L2'), 'L2（高密级，原文需授权）');
});

test('审计动作有中文标签，未知动作原样显示', () => {
  assert.match(auditActionLabel('auth.login'), /登录/);
  assert.match(auditActionLabel('project.update'), /项目/);
  assert.match(auditActionLabel('file.update'), /文件/);
  assert.match(auditActionLabel('ticket.redeem'), /核销/);
  assert.match(auditActionLabel('grant.approve'), /批准/);
  assert.equal(auditActionLabel('unknown.action'), 'unknown.action');
});

test('truncate', () => {
  assert.equal(truncate('abcdef', 4), 'abcd…');
  assert.equal(truncate('abc', 4), 'abc');
});

test('isAdminUser 兼容 is_admin 缺失时的预置 admin 降级', () => {
  assert.equal(isAdminUser({ is_admin: true, username: 'alice' }), true);
  assert.equal(isAdminUser({ is_admin: false, username: 'admin' }), false);
  assert.equal(isAdminUser({ username: 'admin' }), true);
  assert.equal(isAdminUser({ username: 'bob' }), false);
  assert.equal(isAdminUser(null), false);
});

test('effectiveAccessStatus 优先使用服务端字段，缺失时按 owner/L1 降级', () => {
  const base = { file_id: 'f1', classification: 'L2' as const };
  assert.equal(effectiveAccessStatus({ ...base, access_status: 'granted' }, 'me', 'owner'), 'granted');
  assert.equal(effectiveAccessStatus({ ...base }, 'owner', 'owner'), 'owner');
  assert.equal(effectiveAccessStatus({ ...base, classification: 'L1' }, 'me', 'owner'), 'direct');
  assert.equal(effectiveAccessStatus({ ...base }, 'me', 'owner'), 'requestable');
  // hidden 非 owner（含 admin 可见的 hidden L1）：服务端返回 requestable，优先于 L1 降级。
  assert.equal(
    effectiveAccessStatus({ ...base, classification: 'L1', access_status: 'requestable' }, 'me', 'owner'),
    'requestable',
  );
});

test('用户/组/主体显示：名称优先，缺失回退未解析占位而非 UUID', () => {
  const users = new Map([
    ['u1', { user_id: 'u1', username: 'alice', display_name: 'Alice 运营' }],
  ]);
  const groups = new Map([['g1', { group_id: 'g1', name: '运营组' }]]);
  assert.equal(resolveUserLabel(users, 'u1'), 'Alice 运营（alice）');
  assert.equal(resolveUserLabel(users, 'u2'), '用户（未解析）');
  assert.equal(resolveGroupLabel(groups, 'g1'), '运营组');
  assert.equal(resolveGroupLabel(groups, 'g2'), '用户组（未解析）');
  assert.deepEqual(subjectDisplay({ type: 'user', id: 'u1' }, users, groups), {
    kind: 'user',
    name: 'Alice 运营（alice）',
    raw: '用户 u1',
    unresolved: false,
  });
  assert.deepEqual(subjectDisplay({ type: 'user', id: 'u2' }, users, groups), {
    kind: 'user',
    name: '用户（未解析）',
    raw: '用户 u2',
    unresolved: true,
  });
  assert.deepEqual(subjectDisplay({ type: 'group', id: 'g1' }, users, groups), {
    kind: 'group',
    name: '运营组',
    raw: '用户组 g1',
    unresolved: false,
  });
  assert.deepEqual(subjectDisplay({ type: 'group', id: 'g2' }), {
    kind: 'group',
    name: '用户组（未解析）',
    raw: '用户组 g2',
    unresolved: true,
  });
});

test('subjectDisplay 优先服务端补充字段，并兼容仅显示名/仅用户名/同名', () => {
  const users = new Map([['u1', { user_id: 'u1', username: 'alice', display_name: '旧名字' }]]);
  // 服务端按当前记录解析的字段优先于本地目录。
  assert.deepEqual(subjectDisplay({ type: 'user', id: 'u1', display_name: '李娜', username: 'lina' }, users), {
    kind: 'user',
    name: '李娜（lina）',
    raw: '用户 u1',
    unresolved: false,
  });
  assert.equal(subjectDisplay({ type: 'user', id: 'u1', display_name: '李娜' }, users).name, '李娜');
  assert.equal(subjectDisplay({ type: 'user', id: 'u1', username: 'lina' }, users).name, '@lina');
  assert.equal(subjectDisplay({ type: 'group', id: 'g1', display_name: '运营分析组' }).name, '运营分析组');
  assert.equal(subjectDisplay({ type: 'user', id: 'u1', display_name: 'lina', username: 'lina' }).name, 'lina');
});

test('连接器名称展示：名称+所有者，缺失回退未命名连接器', () => {
  assert.equal(connectorDisplayName('财务连接器'), '财务连接器');
  assert.equal(connectorDisplayName('   '), '未命名连接器');
  assert.equal(connectorDisplayName(undefined), '未命名连接器');
  assert.equal(connectorLabel('财务连接器', { display_name: 'Alice 运营' }), '财务连接器（Alice 运营）');
  assert.equal(connectorLabel(undefined, { display_name: 'Alice 运营' }), '未命名连接器（Alice 运营）');
  assert.equal(connectorLabel(undefined, undefined), '未命名连接器');
});

test('auditActorDisplay：名称优先，缺失显示未解析占位，不回退 UUID', () => {
  const uid = '11111111-1111-1111-1111-111111111111';
  assert.deepEqual(auditActorDisplay({ type: 'user', id: uid, display_name: 'Alice 运营', username: 'alice' }), {
    kindLabel: '用户',
    name: 'Alice 运营',
    username: 'alice',
    raw: uid,
    unresolved: false,
  });
  assert.deepEqual(auditActorDisplay({ type: 'user', id: uid, username: 'alice' }), {
    kindLabel: '用户',
    name: 'alice',
    username: 'alice',
    raw: uid,
    unresolved: false,
  });
  assert.deepEqual(auditActorDisplay({ type: 'user', id: uid }), {
    kindLabel: '用户',
    name: '用户（未解析）',
    username: undefined,
    raw: uid,
    unresolved: true,
  });
  assert.equal(auditActorDisplay({ type: 'user', id: uid, display_name: '李娜' }).name, '李娜');
  assert.equal(auditActorDisplay({ type: 'connector', id: 'c1', connector_name: '财务连接器' }).name, '财务连接器');
  assert.equal(auditActorDisplay({ type: 'connector', id: 'c1' }).name, '连接器（未解析）');
  assert.equal(auditActorDisplay({ type: 'system', id: 'system' }).name, '系统');
  assert.equal(auditActorDisplay({ type: 'weird', id: 'x' }).name, 'weird（未解析）');
});

test('auditResourceDisplay：项目/文件/组/连接器/用户名称优先，缺失不回退 UUID', () => {
  const id = '22222222-2222-2222-2222-222222222222';
  assert.equal(auditResourceDisplay({ type: 'group', id, group_name: '运营组' }).label, '组名：运营组');
  assert.equal(auditResourceDisplay({ type: 'group', id }).label, '用户组（未解析）');
  assert.equal(auditResourceDisplay({ type: 'project', id, project_name: '2026 经营分析' }).label, '项目：2026 经营分析');
  assert.equal(auditResourceDisplay({ type: 'project', id }).label, '项目（当前不可见）');
  assert.equal(
    auditResourceDisplay({ type: 'file', id, project_name: '2026 经营分析', path: '收入/周报.md' }).label,
    '2026 经营分析 / 收入/周报.md',
  );
  assert.equal(auditResourceDisplay({ type: 'file', id, path: '收入/周报.md' }).label, '收入/周报.md');
  assert.equal(auditResourceDisplay({ type: 'file', id, display_name: '周报.md' }).label, '周报.md');
  assert.equal(auditResourceDisplay({ type: 'file', id }).label, '文件（当前不可见）');
  assert.equal(auditResourceDisplay({ type: 'connector', id, connector_name: '财务连接器' }).label, '连接器：财务连接器');
  assert.equal(auditResourceDisplay({ type: 'connector', id }).label, '连接器（未解析）');
  assert.equal(auditResourceDisplay({ type: 'user', id, display_name: '李娜' }).label, '用户：李娜');
  assert.equal(auditResourceDisplay({ type: 'user', id }).label, '用户（未解析）');
  assert.equal(auditResourceDisplay({ type: 'pat', id, display_name: 'cli-token' }).label, 'PAT：cli-token');
  assert.equal(auditResourceDisplay({ type: 'grant', id, display_name: '授权记录' }).label, '授权记录');
  assert.equal(auditResourceDisplay({ type: 'grant', id }).label, '授权（未解析）');
  // 原始 ID 只保留在 rawId 供技术详情，不进入主列 label。
  for (const r of [{ type: 'project', id }, { type: 'file', id }, { type: 'group', id }]) {
    const d = auditResourceDisplay(r);
    assert.equal(d.label.includes(id), false);
    assert.equal(d.rawId, id);
  }
});
