// 授权/待办资源展示解析：优先使用服务端按可见性补充的名称/路径/密级/所有者。
// 授权/待办列表不再通过 /search + /projects/detail 二次解析；不可见或旧响应缺字段时
// 只显示“项目（当前不可见）/文件（当前不可见）”占位，不在主区域回退为 UUID。
import type { Classification, Grant, GrantResource, ResourceRef } from '../types';

export interface ResolvedResource {
  ref: ResourceRef;
  /** 服务端是否返回了可读名称/路径（资源对调用方可见）。 */
  resolved: boolean;
  label: string;
  detail: string;
  classification?: Classification;
  ownerId?: string;
  projectId?: string;
  fileId?: string;
  path?: string;
}

/** 单条授权资源 → 展示模型（只读、无网络请求）。 */
export function resolveGrantResource(resource: GrantResource): ResolvedResource {
  const ref: ResourceRef = { type: resource.type, id: resource.id };
  const owner = resource.owner;
  const ownerId = owner?.user_id;
  const classification = resource.classification;
  const ownerText = owner?.display_name ? `所有者 ${owner.display_name}` : '';

  if (resource.type === 'project') {
    const projectName = resource.project_name?.trim();
    const projectId = resource.project_id ?? resource.id;
    if (!projectName) {
      return {
        ref,
        resolved: false,
        label: '项目（当前不可见）',
        detail: '',
        classification,
        ownerId,
        projectId,
      };
    }
    const detailParts = [ownerText, classification ? `最高密级 ${classification}` : ''].filter(Boolean);
    return {
      ref,
      resolved: true,
      label: `项目：${projectName}`,
      detail: detailParts.join(' · '),
      classification,
      ownerId,
      projectId,
    };
  }

  const projectName = resource.project_name?.trim();
  const path = resource.file_path?.trim();
  const projectId = resource.project_id;
  if (!projectName && !path) {
    return {
      ref,
      resolved: false,
      label: '文件（当前不可见）',
      detail: '',
      classification,
      ownerId,
      projectId,
      fileId: resource.id,
    };
  }
  const label = path ? (projectName ? `${projectName} / ${path}` : `文件：${path}`) : `项目：${projectName}`;
  const detailParts = [ownerText, classification ? `密级 ${classification}` : ''].filter(Boolean);
  return {
    ref,
    resolved: true,
    label,
    detail: detailParts.join(' · '),
    classification,
    ownerId,
    projectId,
    fileId: resource.id,
    path,
  };
}

/** 批量解析授权资源。 */
export function resolveGrantResources(grant: Pick<Grant, 'resources'>): ResolvedResource[] {
  return grant.resources.map((resource) => resolveGrantResource(resource));
}

/**
 * 当前用户是否为授权涉及的全部资源的所有者（保守判断）：
 * 仅当每个资源都由服务端返回 owner 且等于当前用户时为 true；任一不可见/未解析则为 false。
 */
export function isGrantResourceOwner(
  grant: Pick<Grant, 'resources'>,
  userId: string | undefined | null,
): boolean {
  if (!userId || grant.resources.length === 0) return false;
  return grant.resources.every((resource) => resource.owner?.user_id === userId);
}

/**
 * 由授权响应中的资源视图构造 projectId 查询函数（供 canRevokeGrant 使用）。
 * 优先使用资源自带 project_id；缺失时项目资源回退自身 id，文件资源保守返回 undefined。
 */
export function grantProjectIdLookup(grant: Pick<Grant, 'resources'>): (ref: ResourceRef) => string | undefined {
  return (ref) => {
    const found = grant.resources.find((resource) => resource.type === ref.type && resource.id === ref.id);
    if (found) {
      if (found.type === 'project') return found.project_id ?? found.id;
      return found.project_id;
    }
    return ref.type === 'project' ? ref.id : undefined;
  };
}
