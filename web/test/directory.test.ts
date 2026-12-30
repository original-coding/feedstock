import { test } from 'node:test';
import assert from 'node:assert/strict';
import { loadDirectoryData } from '../src/lib/directory';
import type { ApiClient } from '../src/lib/api';
import type { Group, User } from '../src/types';

const me: User = { user_id: 'u-zhang', username: 'zhangwei', display_name: '张伟', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false };
const lina: User = { user_id: 'u-lina', username: 'lina', display_name: '李娜', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false };
const chen: User = { user_id: 'u-chen', username: 'chenjing', display_name: '陈静', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false };
const wang: User = { user_id: 'u-wang', username: 'wangqiang', display_name: '王强', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false };

const groups: Group[] = [
  { group_id: 'g-ops', name: '运营分析组', owner: { user_id: me.user_id, display_name: me.display_name }, created_at: '2026-01-01T00:00:00Z' },
  { group_id: 'g-rd', name: '研发文档组', owner: { user_id: wang.user_id, display_name: wang.display_name }, created_at: '2026-01-01T00:00:00Z' },
];
const members: Record<string, User[]> = { 'g-ops': [lina, chen], 'g-rd': [lina] };

function fakeApi(overrides: Record<string, unknown> = {}): ApiClient {
  return {
    listGroups: async () => groups,
    listUsers: async () => [me, lina, chen, wang],
    listGroupMembers: async (groupId: string) => members[groupId] ?? [],
    listGrantSubjectCandidates: async () => {
      throw new Error('forbidden');
    },
    ...overrides,
  } as unknown as ApiClient;
}

test('管理员可解析全部用户', async () => {
  const d = await loadDirectoryData(fakeApi(), me, true);
  assert.equal(d.users.length, 4);
  assert.equal(d.groups.length, 2);
});

test('非管理员授权管理者可通过授权候选人接口解析全部候选用户', async () => {
  const d = await loadDirectoryData(
    fakeApi({ listGrantSubjectCandidates: async () => [lina, chen, wang] }),
    me,
    false,
  );
  const ids = d.users.map((u) => u.user_id).sort();
  assert.deepEqual(ids, ['u-chen', 'u-lina', 'u-wang', 'u-zhang'].sort());
});

test('无授权候选权限的组 owner 回退为自己与所拥有组的成员，不包含其他组/无关用户', async () => {
  const d = await loadDirectoryData(fakeApi(), me, false);
  const ids = d.users.map((u) => u.user_id).sort();
  assert.deepEqual(ids, ['u-chen', 'u-lina', 'u-zhang'].sort());
});

test('非管理员非组 owner 只解析自己', async () => {
  const d = await loadDirectoryData(fakeApi(), lina, false);
  assert.deepEqual(d.users.map((u) => u.user_id), ['u-lina']);
});
