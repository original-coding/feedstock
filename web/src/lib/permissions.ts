// 前端权限提示（仅用于展示/禁用按钮；所有裁决仍由中心服务端完成）。
// 依据：docs/current.md 第 3、8 节。

import type { Classification, GrantAction, GrantState, ResourceRef, ResourceType, SubjectRef } from '../types';

export type { ResourceRef, ResourceType, SubjectRef };

export interface GrantView {
  grant_id?: string;
  action: GrantAction;
  state: GrantState;
  resources: ResourceRef[];
  subject: SubjectRef;
  expires_at?: string;
  /** 发起人（Grant 响应可选补充字段）；用于识别“我发起的”与创建者撤回。 */
  created_by?: { user_id: string; display_name?: string };
}

export interface UserLike {
  user_id: string;
  username?: string;
  is_admin?: boolean;
}

export interface ProjectLike {
  project_id: string;
  owner: { user_id: string };
}

export interface FileLike {
  file_id: string;
  classification: Classification;
}

export interface EditPermissions {
  summaryTags: boolean;
  discoverability: boolean;
}

function isAdminUser(user: UserLike | null | undefined): boolean {
  if (!user) return false;
  if (typeof user.is_admin === 'boolean') return user.is_admin;
  return user.username === 'admin';
}

/** 有效授权：state=active 且未过期（expires_at 缺失时按 active 处理）。 */
export function isActiveGrant(grant: GrantView, now: number = Date.now()): boolean {
  if (grant.state !== 'active') return false;
  if (grant.expires_at) {
    const exp = Date.parse(grant.expires_at);
    if (Number.isFinite(exp) && exp <= now) return false;
  }
  return true;
}

function grantCovers(grant: GrantView, resource: ResourceRef, projectId: string | undefined): boolean {
  return grant.resources.some((r) => {
    if (r.type === 'project' && resource.type === 'project') return r.id === resource.id;
    if (resource.type === 'file') {
      if (r.type === 'file') return r.id === resource.id;
      // 项目级授权覆盖项目下所有文件
      if (r.type === 'project') return !!projectId && r.id === projectId;
    }
    return false;
  });
}

/** 是否存在覆盖该资源的有效 manage_grants（项目级覆盖文件；文件级不覆盖项目）。 */
export function hasActiveManageGrant(
  grants: GrantView[],
  resource: ResourceRef,
  projectId: string | undefined,
  now: number = Date.now(),
): boolean {
  return grants.some(
    (g) => g.action === 'manage_grants' && isActiveGrant(g, now) && grantCovers(g, resource, projectId),
  );
}

/** 是否能管理该资源的普通授权（owner/admin/有效 manage_grants）。 */
export function canManageGrantsForResource(
  grants: GrantView[],
  user: UserLike | null | undefined,
  project: ProjectLike,
  resource: ResourceRef,
  now: number = Date.now(),
): boolean {
  if (!user) return false;
  if (isAdminUser(user)) return true;
  if (project.owner.user_id === user.user_id) return true;
  return hasActiveManageGrant(grants, resource, project.project_id, now);
}

/**
 * 项目编辑权限：owner/admin 可改摘要/标签/discoverability；项目级有效 manage_grants 仅可改摘要/标签。
 */
export function canEditProject(
  grants: GrantView[],
  user: UserLike | null | undefined,
  project: ProjectLike,
  now: number = Date.now(),
): EditPermissions {
  if (!user) return { summaryTags: false, discoverability: false };
  if (isAdminUser(user) || project.owner.user_id === user.user_id) {
    return { summaryTags: true, discoverability: true };
  }
  const summaryTags = hasActiveManageGrant(grants, { type: 'project', id: project.project_id }, project.project_id, now);
  return { summaryTags, discoverability: false };
}

/**
 * 文件编辑权限：owner/admin 可改摘要/discoverability；仅**项目级**有效 manage_grants 可改摘要。
 * 文件级 manage_grants 只能管理该文件授权，不能修改文件摘要（docs/current.md 8.4）。
 */
export function canEditFile(
  grants: GrantView[],
  user: UserLike | null | undefined,
  project: ProjectLike,
  _file: FileLike,
  now: number = Date.now(),
): EditPermissions {
  if (!user) return { summaryTags: false, discoverability: false };
  if (isAdminUser(user) || project.owner.user_id === user.user_id) {
    return { summaryTags: true, discoverability: true };
  }
  // 仅项目级 manage_grants 覆盖文件编辑；文件级 manage_grants 不授予内容更新权。
  const summaryTags = hasActiveManageGrant(
    grants,
    { type: 'project', id: project.project_id },
    project.project_id,
    now,
  );
  return { summaryTags, discoverability: false };
}

export interface RevokeContext {
  me: UserLike;
  isAdmin: boolean;
  isResourceOwner: boolean;
  subjectIsMe: boolean;
  projectIdOf: (ref: ResourceRef) => string | undefined;
  now?: number;
}

/**
 * 是否展示撤销入口（服务端仍裁决）：
 * - admin 任意；
 * - 资源 owner 任意；
 * - 受益人本人（personal 授权；manage_grants 可放弃）；
 * - 发起人本人（`created_by`；用于撤回自己发起的待审批/已生效申请）；
 * - 普通授权：当前有效 manage_grants 持有者；
 * - manage_grants 授权：仅 admin/owner/受益人本人/发起人本人（其他管理者不能撤销他人管理权）。
 * 注：`created_by` 为可选补充字段；缺失时保守退回原有判断（不影响服务端最终裁决）。
 */
export function canRevokeGrant(grants: GrantView[], grant: GrantView, ctx: RevokeContext): boolean {
  if (ctx.isAdmin || ctx.isResourceOwner || ctx.subjectIsMe) return true;
  if (grant.created_by && grant.created_by.user_id === ctx.me.user_id) return true;
  if (grant.action === 'manage_grants') return false;
  const now = ctx.now ?? Date.now();
  return grant.resources.every((ref) => {
    const projectId = ref.type === 'project' ? ref.id : ctx.projectIdOf(ref);
    if (!projectId) return false;
    return hasActiveManageGrant(grants, ref, projectId, now);
  });
}

export interface ApproveContext {
  isResourceOwner: boolean;
  subjectIsMe: boolean;
  subjectGroupIncludesMe: boolean;
}

/** 是否可审批：仅 pending、资源 owner、且审批人不是受益人（本人或所在组）。 */
export function canApproveGrant(grant: GrantView, ctx: ApproveContext): boolean {
  if (grant.state !== 'pending') return false;
  if (!ctx.isResourceOwner) return false;
  if (grant.subject.type === 'user') return !ctx.subjectIsMe;
  // 组受益人：若已知自己在组内则不可审批；未知时由服务端最终裁决。
  return !ctx.subjectGroupIncludesMe;
}

export interface GrantCandidateResource {
  ref: ResourceRef;
  projectId: string;
  ownerId: string;
  classification?: Classification;
  /** 展示用名称（可选）。 */
  label?: string;
  /** 展示用补充信息（可选）。 */
  detail?: string;
}

/**
 * 能否对该批资源主动发起授权：admin；或全部资源均为本人所有；或全部资源被有效 manage_grants 覆盖。
 */
export function canGrantResources(
  grants: GrantView[],
  user: UserLike | null | undefined,
  resources: GrantCandidateResource[],
  now: number = Date.now(),
): boolean {
  if (!user || resources.length === 0) return false;
  if (isAdminUser(user)) return true;
  if (resources.every((r) => r.ownerId === user.user_id)) return true;
  return resources.every((r) => {
    if (r.ref.type === 'project') {
      return hasActiveManageGrant(grants, r.ref, r.ref.id, now);
    }
    return hasActiveManageGrant(grants, r.ref, r.projectId, now);
  });
}

/** 授权表单预校验：批量同密级、fetch_raw 仅 L2、不能空选。 */
export function validateGrantSelection(
  resources: Array<{ classification?: Classification }>,
  action: GrantAction,
): string | null {
  if (resources.length === 0) return '请至少选择一个资源';
  if (action === 'manage_grants') return null;
  const classes = new Set(resources.map((r) => r.classification));
  if (classes.size > 1) {
    return '批量 view/fetch_raw 授权只能选择同一密级的资源；请按密级拆分';
  }
  if (action === 'fetch_raw' && resources.some((r) => r.classification === 'L1')) {
    return 'fetch_raw 仅适用于 L2 资源；L1 文件可直接获取，无需申请或授权';
  }
  return null;
}

/** 资源引用的展示 key（用于去重/映射）。 */
export function resourceKey(ref: ResourceRef): string {
  return `${ref.type}:${ref.id}`;
}

/** 用于撤销上下文：文件资源找不到所属项目时返回 undefined（保守拒绝）。 */
export function makeProjectIdLookup(
  fileToProject: Map<string, string>,
): (ref: ResourceRef) => string | undefined {
  return (ref) => (ref.type === 'project' ? ref.id : fileToProject.get(ref.id));
}
