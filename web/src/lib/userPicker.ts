// 用户选择器纯函数：按名称（显示名/用户名）或用户 ID 匹配候选；无匹配时回退全部可添加用户。
import type { User } from '../types';

export interface CandidateResult {
  users: User[];
  /** 输入非空但没有任何匹配时，回退展示全部候选用户。 */
  fallback: boolean;
}

export function userOptionLabel(user: Pick<User, 'display_name' | 'username'>): string {
  return `${user.display_name}（@${user.username}）`;
}

export function matchesUserQuery(
  user: Pick<User, 'user_id' | 'username' | 'display_name'>,
  query: string,
): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return (
    user.display_name.toLowerCase().includes(q) ||
    user.username.toLowerCase().includes(q) ||
    user.user_id.toLowerCase().includes(q)
  );
}

/** 输入为空 → 全部候选；有匹配 → 仅匹配项；无匹配 → 回退全部候选（fallback=true）。 */
export function candidateUsers(users: User[], query: string): CandidateResult {
  const q = query.trim();
  if (!q) return { users, fallback: false };
  const matched = users.filter((u) => matchesUserQuery(u, q));
  if (matched.length > 0) return { users: matched, fallback: false };
  return { users, fallback: true };
}

/**
 * 输入是否仅命中用户 ID（未命中显示名/用户名）：
 * 用户选择器默认不展示 UUID，只有用户主动粘贴/输入 ID 时才显示“按 ID 匹配”的次要提示。
 */
export function matchesUserIdOnly(
  user: Pick<User, 'user_id' | 'username' | 'display_name'>,
  query: string,
): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return false;
  if (!user.user_id.toLowerCase().includes(q)) return false;
  return !user.display_name.toLowerCase().includes(q) && !user.username.toLowerCase().includes(q);
}
