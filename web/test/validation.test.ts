import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  PASSWORD_HINT,
  parseTags,
  toIsoFromLocalInput,
  validateConnectorName,
  validateCreateUser,
  validateDays,
  validateGrantPurpose,
  validateGroupName,
  validatePassword,
  validatePasswordChange,
  validatePatName,
  validateTags,
  validateUsername,
} from '../src/lib/validation';

test('密码策略：仅 ASCII 可打印、至少 8 位、同时含字母与数字', () => {
  assert.equal(validatePassword('abc12345'), null);
  assert.equal(validatePassword('Passw0rd!'), null);
  assert.equal(validatePassword('a b c d 1'), null); // 空格属于可打印 ASCII
  assert.match(validatePassword('') ?? '', /请输入密码/);
  assert.match(validatePassword('abc1234') ?? '', /8 位/);
  assert.match(validatePassword('abcdefgh') ?? '', /字母和数字/);
  assert.match(validatePassword('12345678') ?? '', /字母和数字/);
  assert.match(validatePassword('密码12345678') ?? '', /ASCII/);
  assert.match(validatePassword('abc1234\n5') ?? '', /ASCII/);
  assert.match(validatePassword('abc12345\t') ?? '', /ASCII/);
  assert.match(PASSWORD_HINT, /8 位/);
  assert.match(PASSWORD_HINT, /字母/);
});

test('改密表单校验：当前密码、新密码策略、两次输入一致', () => {
  assert.deepEqual(validatePasswordChange('init-pass-1', 'new-pass-2', 'new-pass-2'), {});
  const weak = validatePasswordChange('init-pass-1', 'short', 'short');
  assert.match(weak.new_password ?? '', /8 位/);
  const mismatch = validatePasswordChange('init-pass-1', 'new-pass-2', 'new-pass-3');
  assert.match(mismatch.confirm ?? '', /不一致/);
  const missing = validatePasswordChange('', '', '');
  assert.match(missing.current ?? '', /当前密码/);
  assert.match(missing.new_password ?? '', /请输入新密码/);
});

test('用户名校验：1..64，仅字母数字下划线点连字符', () => {
  assert.equal(validateUsername('alice_1-x.y'), null);
  assert.match(validateUsername('') ?? '', /请输入用户名/);
  assert.match(validateUsername('bad name') ?? '', /字母、数字/);
  assert.match(validateUsername('a/b') ?? '', /字母、数字/);
  assert.match(validateUsername('a'.repeat(65)) ?? '', /64/);
});

test('创建用户校验：用户名 + 显示名', () => {
  assert.deepEqual(validateCreateUser({ username: 'bob', display_name: 'Bob' }), {});
  const errs = validateCreateUser({ username: 'bad name', display_name: '  ' });
  assert.ok(errs.username);
  assert.ok(errs.display_name);
});

test('标签输入按逗号/中文逗号/换行切分并去空白，保留重复与顺序', () => {
  assert.deepEqual(parseTags('运营, 周会,财务，收入\n运营'), ['运营', '周会', '财务', '收入', '运营']);
  assert.deepEqual(parseTags('  '), []);
  assert.deepEqual(parseTags(''), []);
});

test('标签校验：≤128 个、每项 1..64', () => {
  assert.equal(validateTags(['运营', '周会']), null);
  assert.equal(validateTags([]), null);
  assert.match(validateTags(Array.from({ length: 129 }, (_, i) => `t${i}`)) ?? '', /128/);
  assert.match(validateTags(['a'.repeat(65)]) ?? '', /64/);
  assert.match(validateTags(['ok', '']) ?? '', /不能为空/);
});

test('期限/用途/组名/PAT 名校验', () => {
  assert.equal(validateDays(1), null);
  assert.equal(validateDays(3650), null);
  assert.match(validateDays(0) ?? '', /1.*3650/);
  assert.match(validateDays(3651) ?? '', /1.*3650/);
  assert.match(validateDays(1.5) ?? '', /整数/);
  assert.equal(validateGrantPurpose('运营周会分析'), null);
  assert.match(validateGrantPurpose('') ?? '', /用途/);
  assert.match(validateGrantPurpose('x'.repeat(1025)) ?? '', /1024/);
  assert.equal(validateGroupName('运营组'), null);
  assert.match(validateGroupName('') ?? '', /组名/);
  assert.match(validateGroupName('x'.repeat(129)) ?? '', /128/);
  assert.equal(validatePatName('cli-token'), null);
  assert.match(validatePatName('') ?? '', /名称/);
  assert.match(validatePatName('x'.repeat(65)) ?? '', /64/);
});

test('连接器名称校验：可选（留空=未命名），1–128 字符，禁止控制字符', () => {
  assert.equal(validateConnectorName(''), null);
  assert.equal(validateConnectorName('   '), null);
  assert.equal(validateConnectorName('财务连接器'), null);
  assert.equal(validateConnectorName('x'.repeat(128)), null);
  assert.match(validateConnectorName('x'.repeat(129)) ?? '', /128/);
  assert.match(validateConnectorName('bad\nname') ?? '', /控制字符/);
  assert.match(validateConnectorName('bad\u0000name') ?? '', /控制字符/);
});

test('datetime-local 输入转换为 UTC RFC3339，空值/非法值返回 undefined', () => {
  const iso = toIsoFromLocalInput('2026-12-15T10:30');
  assert.equal(iso, new Date(2026, 11, 15, 10, 30).toISOString());
  assert.equal(toIsoFromLocalInput(''), undefined);
  assert.equal(toIsoFromLocalInput('not-a-date'), undefined);
});
