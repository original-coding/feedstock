import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  accessStatusLabel,
  accessSummaryLabel,
  auditActionLabel,
  classificationTitle,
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
  shortId,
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

test('formatNetwork 展示 IPv4/IPv6 与端口，缺省为 —', () => {
  assert.equal(formatNetwork({ ip: '127.0.0.1', port: 54321 }), '127.0.0.1:54321');
  assert.equal(formatNetwork({ ip: '10.0.0.8' }), '10.0.0.8');
  assert.equal(formatNetwork({ ip: '::1', port: 443 }), '[::1]:443');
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

test('shortId / truncate', () => {
  assert.equal(shortId('1234567890abcdef', 8), '12345678');
  assert.equal(shortId('abc', 8), 'abc');
  assert.equal(shortId(''), '—');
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
  // hidden 非 owner（含 admin 可见的 hidden L1）：服务端返回 requestable，优先于 L1 降级（T07 A1）。
  assert.equal(
    effectiveAccessStatus({ ...base, classification: 'L1', access_status: 'requestable' }, 'me', 'owner'),
    'requestable',
  );
});

test('用户/组/主体显示：已知用户显示姓名+用户名，未知回退缩写 ID', () => {
  const users = new Map([
    ['u1', { user_id: 'u1', username: 'alice', display_name: 'Alice 运营' }],
  ]);
  const groups = new Map([['g1', { group_id: 'g1', name: '运营组' }]]);
  assert.equal(resolveUserLabel(users, 'u1'), 'Alice 运营（alice）');
  assert.equal(resolveUserLabel(users, 'u2'), '用户 u2');
  assert.equal(resolveGroupLabel(groups, 'g1'), '运营组');
  assert.equal(resolveGroupLabel(groups, 'g2'), '用户组 g2');
  assert.deepEqual(subjectDisplay({ type: 'user', id: 'u1' }, users, groups), {
    kind: 'user',
    name: 'Alice 运营（alice）',
    raw: '用户 u1',
  });
  assert.deepEqual(subjectDisplay({ type: 'group', id: 'g1' }, users, groups), {
    kind: 'group',
    name: '运营组',
    raw: '用户组 g1',
  });
});
