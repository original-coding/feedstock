// 把授权/待办里的 resource ref（只有 project/file ID）解析为可展示的项目名、路径、密级、所有者。
// 契约限制：授权列表只返回资源 ID；文件 ID → 所属项目需借助项目详情解析（MVP 规模有限）。
//
// 为减少无意义的 project.view / file.view 审计与请求数：
//  - 只对授权实际引用的项目、以及当前用户自己拥有的项目先取详情；
//  - 若仍有文件 ID 未解析（例如作为受益人收到他人项目的文件授权），再按可见项目补取一次；
//  - 没有任何授权时完全不取项目详情。
import type { ApiClient } from './api';
import { shortId, truncate } from './format';
import type {
  Classification,
  FileDetail,
  Grant,
  ProjectCard,
  ProjectDetail,
  ResourceRef,
  SearchPage,
} from '../types';

export interface ResolvedResource {
  ref: ResourceRef;
  resolved: boolean;
  label: string;
  detail: string;
  summary?: string;
  classification?: Classification;
  ownerId?: string;
  projectId?: string;
  fileId?: string;
  path?: string;
  project?: ProjectDetail;
  file?: FileDetail;
}

export interface ResourceIndex {
  projects: Map<string, ProjectDetail>;
  files: Map<string, { file: FileDetail; project: ProjectDetail }>;
  resolve: (ref: ResourceRef) => ResolvedResource;
  projectIdOf: (ref: ResourceRef) => string | undefined;
}

export interface IndexViewer {
  user_id: string;
  is_admin?: boolean;
}

const EMPTY_SEARCH: SearchPage = { schema_version: '1', items: [], page: 1, page_size: 200, total: 0 };

export async function loadResourceIndex(
  api: ApiClient,
  grants: Grant[] = [],
  viewer?: IndexViewer,
): Promise<ResourceIndex> {
  let search: SearchPage = EMPTY_SEARCH;
  try {
    search = await api.search({ page_size: 200, page: 1 });
  } catch {
    search = EMPTY_SEARCH;
  }
  const cards: ProjectCard[] = search.items;

  const projects = new Map<string, ProjectDetail>();
  const files = new Map<string, { file: FileDetail; project: ProjectDetail }>();

  const fetchInto = async (projectIds: Iterable<string>) => {
    const ids = [...new Set(projectIds)].filter((id) => !projects.has(id));
    if (ids.length === 0) return;
    const entries = await Promise.all(
      ids.map(async (id) => {
        try {
          return [id, await api.getProject(id)] as const;
        } catch {
          return null;
        }
      }),
    );
    for (const entry of entries) {
      if (!entry) continue;
      const [id, detail] = entry;
      projects.set(id, detail);
      for (const file of detail.files) files.set(file.file_id, { file, project: detail });
    }
  };

  const directProjectIds = new Set<string>();
  const fileRefs = new Set<string>();
  for (const g of grants) {
    for (const ref of g.resources) {
      if (ref.type === 'project') directProjectIds.add(ref.id);
      else fileRefs.add(ref.id);
    }
  }

  if (grants.length > 0) {
    const isAdmin = !!viewer?.is_admin;
    const owned = new Set(cards.filter((c) => viewer && c.owner.user_id === viewer.user_id).map((c) => c.project_id));
    const first = new Set<string>([...directProjectIds, ...owned]);
    // 管理员或未提供 viewer 时，如存在文件引用则一次取全可见项目，避免二次扫描
    if (fileRefs.size > 0 && (isAdmin || !viewer)) {
      for (const c of cards) first.add(c.project_id);
    }
    await fetchInto(first);
    const unresolved = [...fileRefs].some((id) => !files.has(id));
    if (unresolved) {
      const remaining = cards.filter((c) => !first.has(c.project_id)).map((c) => c.project_id);
      await fetchInto(remaining);
    }
  }

  const projectIdOf = (ref: ResourceRef): string | undefined => {
    if (ref.type === 'project') return ref.id;
    return files.get(ref.id)?.project.project_id ?? (directProjectIds.has(ref.id) ? ref.id : undefined);
  };

  const resolve = (ref: ResourceRef): ResolvedResource => {
    if (ref.type === 'project') {
      const project = projects.get(ref.id);
      if (project) {
        return {
          ref,
          resolved: true,
          label: `项目：${project.project_name}`,
          detail: `所有者 ${project.owner.display_name} · 最高密级 ${project.project_max_classification}`,
          summary: project.project_summary,
          classification: project.project_max_classification,
          ownerId: project.owner.user_id,
          projectId: project.project_id,
          project,
        };
      }
      return {
        ref,
        resolved: false,
        label: `项目 ${shortId(ref.id, 8)}（当前不可见）`,
        detail: `项目 ID：${ref.id}`,
      };
    }
    const entry = files.get(ref.id);
    if (entry) {
      const { file, project } = entry;
      return {
        ref,
        resolved: true,
        label: `${project.project_name} / ${file.path}`,
        detail: `所有者 ${project.owner.display_name} · 密级 ${file.classification}`,
        summary: file.summary,
        classification: file.classification,
        ownerId: project.owner.user_id,
        projectId: project.project_id,
        fileId: file.file_id,
        path: file.path,
        project,
        file,
      };
    }
    return {
      ref,
      resolved: false,
      label: `文件 ${shortId(ref.id, 8)}（当前不可见）`,
      detail: `文件 ID：${ref.id}`,
    };
  };

  return { projects, files, resolve, projectIdOf };
}

/** 资源摘要（用于卡片/列表的简短展示）。 */
export function resourceSummary(resource: ResolvedResource, max = 120): string {
  if (!resource.summary) return '';
  return truncate(resource.summary.replace(/\s+/g, ' ').trim(), max);
}
