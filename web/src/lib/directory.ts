// 演示/体验优化：非管理员在待办与授权页解析用户显示名。
// 管理员通过 /users/list 获取全部用户。
// 资源所有者、系统管理员和有效 manage_grants 持有者可通过 /grants/subject-candidates
// 获取全部启用用户；其他普通用户（无授权管理能力）回退为：
//   - 自己；
//   - 自己作为 owner 的用户组的成员（/groups/members/list 允许管理员或组 owner）。
// 其他用户仍在待办/授权中回退为 UUID（已知契约缺口，见 docs/web.md 8.2）。
import type { ApiClient } from './api';
import type { Group, User } from '../types';

export interface DirectoryData {
  users: User[];
  groups: Group[];
}

export async function loadDirectoryData(
  api: ApiClient,
  me: User | null | undefined,
  isAdmin: boolean,
): Promise<DirectoryData> {
  const groups = await api.listGroups().catch(() => [] as Group[]);
  const byId = new Map<string, User>();
  if (me) byId.set(me.user_id, me);
  if (isAdmin) {
    const all = await api.listUsers().catch(() => [] as User[]);
    for (const u of all) byId.set(u.user_id, u);
  } else if (me) {
    const candidates = await api.listGrantSubjectCandidates().catch(() => null);
    if (candidates) {
      for (const u of candidates) byId.set(u.user_id, u);
    } else {
      const owned = groups.filter((g) => g.owner?.user_id === me.user_id);
      for (const g of owned) {
        const members = await api.listGroupMembers(g.group_id).catch(() => [] as User[]);
        for (const m of members) byId.set(m.user_id, m);
      }
    }
  }
  return { users: Array.from(byId.values()), groups };
}
