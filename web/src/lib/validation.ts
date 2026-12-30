// 表单校验：与服务端规则一致的前端预校验（服务端仍会二次裁决）。
// 密码策略（docs/current.md 第 2 节）：仅 ASCII 可打印字符，至少 8 位，至少包含字母和数字。

export const PASSWORD_HINT = '至少 8 位，仅允许 ASCII 可打印字符，且同时包含字母和数字';

const ASCII_PRINTABLE = /^[\x20-\x7E]+$/;
const USERNAME_PATTERN = /^[A-Za-z0-9_.-]+$/;

export function validatePassword(password: string): string | null {
  if (!password) return '请输入密码';
  if (!ASCII_PRINTABLE.test(password)) return '密码只能包含 ASCII 可打印字符（不含中文与控制字符）';
  if (password.length < 8) return '密码至少 8 位';
  if (!/[A-Za-z]/.test(password) || !/[0-9]/.test(password)) return '密码必须同时包含字母和数字';
  return null;
}

export interface PasswordChangeErrors {
  current?: string;
  new_password?: string;
  confirm?: string;
}

export function validatePasswordChange(current: string, next: string, confirm: string): PasswordChangeErrors {
  const errors: PasswordChangeErrors = {};
  if (!current) errors.current = '请输入当前密码';
  if (!next) {
    errors.new_password = '请输入新密码';
  } else {
    const msg = validatePassword(next);
    if (msg) errors.new_password = msg;
    else if (next === current) errors.new_password = '新密码不能与当前密码相同';
  }
  if (!confirm) {
    errors.confirm = '请再次输入新密码';
  } else if (next && confirm !== next) {
    errors.confirm = '两次输入的新密码不一致';
  }
  return errors;
}

export function validateUsername(username: string): string | null {
  const value = username.trim();
  if (!value) return '请输入用户名';
  if (value.length > 64) return '用户名不能超过 64 个字符';
  if (!USERNAME_PATTERN.test(value)) return '用户名只能包含字母、数字、下划线、点和连字符';
  return null;
}

export function validateCreateUser(input: { username: string; display_name: string }): {
  username?: string;
  display_name?: string;
} {
  const errors: { username?: string; display_name?: string } = {};
  const usernameError = validateUsername(input.username);
  if (usernameError) errors.username = usernameError;
  if (!input.display_name.trim()) errors.display_name = '请输入显示名';
  return errors;
}

/** 标签输入：按英文逗号、中文逗号、换行切分，去除首尾空白；保留重复与输入顺序。 */
export function parseTags(input: string): string[] {
  return input
    .split(/[,，\n]/)
    .map((t) => t.trim())
    .filter((t) => t.length > 0);
}

export function validateTags(tags: string[]): string | null {
  if (tags.length > 128) return '标签不能超过 128 个';
  for (const tag of tags) {
    if (!tag) return '标签不能为空';
    if (tag.length > 64) return '单个标签不能超过 64 个字符';
  }
  return null;
}

export function validateDays(value: number): string | null {
  if (!Number.isFinite(value) || !Number.isInteger(value)) return '有效期必须是 1 到 3650 之间的整数';
  if (value < 1 || value > 3650) return '有效期必须在 1 到 3650 天之间';
  return null;
}

export function validateGrantPurpose(purpose: string): string | null {
  const value = purpose.trim();
  if (!value) return '请填写用途说明';
  if (value.length > 1024) return '用途说明不能超过 1024 个字符';
  return null;
}

export function validateGroupName(name: string): string | null {
  const value = name.trim();
  if (!value) return '请输入组名';
  if (value.length > 128) return '组名不能超过 128 个字符';
  return null;
}

export function validatePatName(name: string): string | null {
  const value = name.trim();
  if (!value) return '请输入 PAT 名称';
  if (value.length > 64) return 'PAT 名称不能超过 64 个字符';
  return null;
}

export function validateDisplayName(name: string): string | null {
  if (!name.trim()) return '请输入显示名';
  return null;
}

/** 连接器名称：可选（留空=未命名）；1–128 个字符，禁止控制字符。 */
export function validateConnectorName(name: string): string | null {
  const value = name.trim();
  if (!value) return null;
  if (value.length > 128) return '连接器名称不能超过 128 个字符';
  if (/[\u0000-\u001f\u007f]/.test(value)) return '连接器名称不能包含控制字符';
  return null;
}

/** datetime-local 值（本地时间）→ UTC RFC3339；空值/非法返回 undefined。 */
export function toIsoFromLocalInput(value: string | undefined | null): string | undefined {
  if (!value) return undefined;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return undefined;
  return d.toISOString();
}

/** UTC RFC3339 → datetime-local 输入值（本地时间）；空/非法返回空串。 */
export function isoToLocalInput(iso: string | undefined | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
