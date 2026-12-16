import { test } from 'node:test';
import assert from 'node:assert/strict';
import { candidateUsers, matchesUserQuery, userOptionLabel } from '../src/lib/userPicker';
import type { User } from '../src/types';

function u(user_id: string, username: string, display_name: string): User {
  return { user_id, username, display_name, enabled: true, created_at: '2026-12-16T00:00:00Z' };
}

const users = [
  u('11111111-1111-1111-1111-111111111111', 'bob', '鲍勃'),
  u('22222222-2222-2222-2222-222222222222', 'charlie', '查理'),
  u('33333333-3333-3333-3333-333333333333', 'zhangsan', '张三'),
];

test('按显示名、用户名（大小写不敏感）与用户 ID 子串匹配', () => {
  assert.equal(matchesUserQuery(users[0], '鲍'), true);
  assert.equal(matchesUserQuery(users[0], 'BOB'), true);
  assert.equal(matchesUserQuery(users[0], '1111-1111'), true);
  assert.equal(matchesUserQuery(users[0], 'charlie'), false);
});

test('输入为空返回全部候选；有匹配只返回匹配项；无匹配回退全部候选', () => {
  assert.deepEqual(candidateUsers(users, '   '), { users, fallback: false });
  const byName = candidateUsers(users, '张');
  assert.deepEqual(byName.users.map((x) => x.username), ['zhangsan']);
  assert.equal(byName.fallback, false);
  const byId = candidateUsers(users, '22222222');
  assert.deepEqual(byId.users.map((x) => x.username), ['charlie']);
  const none = candidateUsers(users, '不存在的用户xyz');
  assert.deepEqual(none.users, users);
  assert.equal(none.fallback, true);
});

test('候选标签同时展示显示名与用户名', () => {
  assert.equal(userOptionLabel(users[2]), '张三（@zhangsan）');
});
