// 数据管理：连接器 → 项目 → 文件树（折叠/展开）、详情、编辑摘要/标签/discoverability、
// 授权/申请/撤销入口；项目所有者/管理员可删除项目在中心的目录与检索索引（不删除连接器原始数据）。
// 编辑、授权与删除按前端权限提示展示，最终由服务端裁决。
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from '../components/Toast';
import { ApplyAccessDialog, CreateGrantDialog, type ApplyTarget, type FixedGrantContext } from '../components/GrantDialogs';
import { EditFileModal, EditProjectModal } from '../components/EditModals';
import { FileAccessActions } from '../components/FileAccessActions';
import { actionTone, grantStateTone } from '../components/GrantCard';
import {
  Badge,
  ConfirmDialog,
  EmptyState,
  ErrorState,
  InlineAlert,
  Loading,
  PageHeader,
  TechDetails,
  TechField,
} from '../components/ui';
import {
  accessStatusLabel,
  accessSummaryLabel,
  classificationTitle,
  connectorLabel,
  discoverabilityLabel,
  effectiveAccessStatus,
  formatDateTime,
  grantActionLabel,
  grantStateLabel,
  subjectDisplay,
  truncate,
} from '../lib/format';
import { grantProjectIdLookup } from '../lib/grantResources';
import {
  canEditFile,
  canEditProject,
  canManageGrantsForResource,
  canRevokeGrant,
} from '../lib/permissions';
import { describeError } from '../lib/problem';
import { buildFileTree, type DirNode } from '../lib/tree';
import { Link, useRouter } from '../router/router';
import type {
  AccessStatus,
  Connector,
  FileDetail,
  Grant,
  ProjectCard,
  ProjectDetail,
  UserRef,
} from '../types';

type Selection = { type: 'project'; projectId: string } | { type: 'file'; projectId: string; fileId: string };

function statusTone(status: AccessStatus): 'green' | 'blue' | 'amber' | 'gray' {
  switch (status) {
    case 'owner':
    case 'direct':
      return 'green';
    case 'granted':
      return 'blue';
    case 'pending':
      return 'amber';
    default:
      return 'gray';
  }
}

function accessSummaryOf(detail: ProjectDetail, meId: string | undefined): 'direct' | 'partial' | 'requestable' {
  if (detail.files.length === 0) return 'requestable';
  const statuses = detail.files.map((f) => effectiveAccessStatus(f, meId, detail.owner.user_id));
  if (statuses.every((s) => s === 'owner' || s === 'direct' || s === 'granted')) return 'direct';
  if (statuses.some((s) => s === 'owner' || s === 'direct' || s === 'granted')) return 'partial';
  return 'requestable';
}

function FileTree({
  node,
  projectId,
  selectedFileId,
  collapsedDirs,
  onToggleDir,
  onSelectFile,
  depth,
}: {
  node: DirNode;
  projectId: string;
  selectedFileId?: string;
  collapsedDirs: Set<string>;
  onToggleDir: (key: string) => void;
  onSelectFile: (file: FileDetail) => void;
  depth: number;
}) {
  return (
    <>
      {node.dirs.map((dir) => {
        const key = `${projectId}:${dir.path}`;
        const collapsed = collapsedDirs.has(key);
        return (
          <div key={key} className="tree-branch">
            <button
              type="button"
              className="tree-node tree-dir"
              style={{ paddingLeft: `${8 + depth * 14}px` }}
              onClick={() => onToggleDir(key)}
              data-testid={`tree-dir-${dir.path}`}
              aria-expanded={!collapsed}
            >
              <span className="tree-caret">{collapsed ? '▸' : '▾'}</span>
              <span className="tree-dir-name">{dir.name}/</span>
              <span className="tree-count">{dir.files.length + dir.dirs.length}</span>
            </button>
            {!collapsed ? (
              <FileTree
                node={dir}
                projectId={projectId}
                selectedFileId={selectedFileId}
                collapsedDirs={collapsedDirs}
                onToggleDir={onToggleDir}
                onSelectFile={onSelectFile}
                depth={depth + 1}
              />
            ) : null}
          </div>
        );
      })}
      {node.files.map((file) => {
        const selected = selectedFileId === file.file_id;
        return (
          <button
            key={file.file_id}
            type="button"
            className={`tree-node tree-file ${selected ? 'selected' : ''}`}
            style={{ paddingLeft: `${8 + depth * 14}px` }}
            onClick={() => onSelectFile(file)}
            title={file.path}
            data-testid={`tree-file-${file.file_id}`}
            data-file-path={file.path}
          >
            <span className="tree-caret tree-caret-file">·</span>
            <span className="tree-file-name">{file.path.split('/').pop()}</span>
            <span className={`tree-cls tree-cls-${file.classification}`}>{file.classification}</span>
            {file.discoverability === 'hidden' ? <span className="tree-flag">隐藏</span> : null}
            {file.discoverability === 'restricted' ? <span className="tree-flag">受限</span> : null}
          </button>
        );
      })}
    </>
  );
}

export function ManagePage() {
  const { api, user, isAdmin } = useAuth();
  const { notify } = useToast();
  const { search } = useRouter();

  const [connectors, setConnectors] = useState<Connector[]>([]);
  const [projects, setProjects] = useState<ProjectCard[]>([]);
  const [grants, setGrants] = useState<Grant[]>([]);
  const [treeLoading, setTreeLoading] = useState(true);
  const [treeError, setTreeError] = useState<string | null>(null);

  const [details, setDetails] = useState<Record<string, ProjectDetail>>({});
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [selection, setSelection] = useState<Selection | null>(null);

  const [expandedConnectors, setExpandedConnectors] = useState<Set<string>>(new Set());
  const [expandedProjects, setExpandedProjects] = useState<Set<string>>(new Set());
  const [collapsedDirs, setCollapsedDirs] = useState<Set<string>>(new Set());

  const [editProjectOpen, setEditProjectOpen] = useState(false);
  const [editFileId, setEditFileId] = useState<string | null>(null);
  const [applyTarget, setApplyTarget] = useState<ApplyTarget | null>(null);
  const [grantContext, setGrantContext] = useState<FixedGrantContext | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<{ grant: Grant; label: string } | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);
  const [deleteProjectOpen, setDeleteProjectOpen] = useState(false);
  const [deleteProjectBusy, setDeleteProjectBusy] = useState(false);
  const [deleteProjectError, setDeleteProjectError] = useState<string | null>(null);
  const [linkError, setLinkError] = useState<string | null>(null);

  const deepLinkRef = useRef('');
  const detailReqRef = useRef(0);

  const loadTree = useCallback(async () => {
    setTreeLoading(true);
    setTreeError(null);
    try {
      const [connList, page, grantList] = await Promise.all([
        api.listConnectors().catch(() => [] as Connector[]),
        api.search({ page: 1, page_size: 200 }),
        api.listGrants().catch(() => [] as Grant[]),
      ]);
      setConnectors(connList);
      setProjects(page.items);
      setGrants(grantList);
      const connIds = new Set<string>();
      for (const c of connList) connIds.add(c.connector_id);
      for (const p of page.items) connIds.add(p.connector_id);
      setExpandedConnectors((prev) => (prev.size > 0 ? prev : connIds));
    } catch (err) {
      setTreeError(describeError(err));
    } finally {
      setTreeLoading(false);
    }
  }, [api]);

  const refreshGrants = useCallback(async () => {
    try {
      setGrants(await api.listGrants());
    } catch {
      // 授权列表刷新失败不阻断详情展示
    }
  }, [api]);

  const refreshDetail = useCallback(
    async (projectId: string, silent = false): Promise<ProjectDetail | null> => {
      const seq = ++detailReqRef.current;
      if (!silent) {
        setDetailLoading(true);
        setDetailError(null);
      }
      try {
        const detail = await api.getProject(projectId);
        if (seq === detailReqRef.current || silent) {
          setDetails((prev) => ({ ...prev, [projectId]: detail }));
        }
        return detail;
      } catch (err) {
        if (!silent && seq === detailReqRef.current) setDetailError(describeError(err));
        return null;
      } finally {
        if (!silent && seq === detailReqRef.current) setDetailLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    void loadTree();
  }, [loadTree]);

  const expandProject = useCallback(
    (projectId: string, expand = true) => {
      setExpandedProjects((prev) => {
        const next = new Set(prev);
        if (expand) next.add(projectId);
        else next.delete(projectId);
        return next;
      });
    },
    [],
  );

  const selectProject = useCallback(
    (projectId: string, opts: { expand?: boolean } = {}) => {
      setSelection({ type: 'project', projectId });
      setDetailError(null);
      if (opts.expand !== false) expandProject(projectId, true);
      const cached = details[projectId];
      if (!cached) void refreshDetail(projectId);
      else void refreshDetail(projectId, true);
    },
    [details, expandProject, refreshDetail],
  );

  const selectFile = useCallback(
    (projectId: string, fileId: string) => {
      setSelection({ type: 'file', projectId, fileId });
      expandProject(projectId, true);
      if (!details[projectId]) void refreshDetail(projectId);
    },
    [details, expandProject, refreshDetail],
  );

  const openFromLink = useCallback(
    async (projectId: string, fileId?: string) => {
      const project = projects.find((p) => p.project_id === projectId);
      if (project) {
        setExpandedConnectors((prev) => new Set(prev).add(project.connector_id));
        expandProject(projectId, true);
      }
      setSelection({ type: 'project', projectId });
      const detail = await refreshDetail(projectId);
      if (fileId && detail?.files.some((f) => f.file_id === fileId)) {
        setSelection({ type: 'file', projectId, fileId });
      }
    },
    [projects, expandProject, refreshDetail],
  );

  // 深链：/manage?project_id=...&file_id=...
  useEffect(() => {
    if (treeLoading) return;
    const p = new URLSearchParams(search);
    const pid = p.get('project_id');
    if (!pid) return;
    const fid = p.get('file_id') ?? undefined;
    const key = `${pid}|${fid ?? ''}`;
    if (deepLinkRef.current === key) return;
    deepLinkRef.current = key;
    setLinkError(null);
    void (async () => {
      if (projects.some((x) => x.project_id === pid)) {
        await openFromLink(pid, fid);
        return;
      }
      // 不在当前搜索结果（例如项目超过一页）：直接尝试详情，不可见时提示
      try {
        const detail = await api.getProject(pid);
        setDetails((prev) => ({ ...prev, [pid]: detail }));
        setExpandedProjects((prev) => new Set(prev).add(pid));
        setSelection(
          fid && detail.files.some((f) => f.file_id === fid)
            ? { type: 'file', projectId: pid, fileId: fid }
            : { type: 'project', projectId: pid },
        );
      } catch (err) {
        setLinkError(describeError(err));
      }
    })();
  }, [search, treeLoading, projects, openFromLink, api]);

  const fileToProject = useMemo(() => {
    const map = new Map<string, string>();
    for (const d of Object.values(details)) {
      for (const f of d.files) map.set(f.file_id, d.project_id);
    }
    return map;
  }, [details]);

  const selectedProjectId = selection?.projectId ?? null;
  const detail = selectedProjectId ? details[selectedProjectId] ?? null : null;
  const selectedFile: FileDetail | null =
    selection?.type === 'file' && detail ? detail.files.find((f) => f.file_id === selection.fileId) ?? null : null;

  const now = Date.now();
  const meId = user?.user_id;

  const projectPerms = useMemo(() => {
    if (!detail || !user) return { summaryTags: false, discoverability: false };
    return canEditProject(grants, user, detail, now);
  }, [detail, grants, user, now]);

  const filePerms = useMemo(() => {
    if (!detail || !selectedFile || !user) return { summaryTags: false, discoverability: false };
    return canEditFile(grants, user, detail, selectedFile, now);
  }, [detail, selectedFile, grants, user, now]);

  const canManageProjectGrants =
    !!detail && !!user && canManageGrantsForResource(grants, user, detail, { type: 'project', id: detail.project_id }, now);
  const canManageFileGrants =
    !!detail && !!selectedFile && !!user && canManageGrantsForResource(grants, user, detail, { type: 'file', id: selectedFile.file_id }, now);

  const resourceGrants = useMemo(() => {
    if (!detail || !selection) return [];
    if (selection.type === 'project') {
      return grants.filter((g) => g.resources.some((r) => r.type === 'project' && r.id === detail.project_id));
    }
    return grants.filter((g) =>
      g.resources.some(
        (r) =>
          (r.type === 'file' && r.id === selection.fileId) ||
          (r.type === 'project' && r.id === detail.project_id),
      ),
    );
  }, [grants, detail, selection]);

  const canRevokeInManage = useCallback(
    (grant: Grant): boolean => {
      if (!user || !detail) return false;
      return canRevokeGrant(grants, grant, {
        me: user,
        isAdmin,
        isResourceOwner: detail.owner.user_id === user.user_id,
        subjectIsMe: grant.subject.type === 'user' && grant.subject.id === user.user_id,
        projectIdOf: (ref) => grantProjectIdLookup(grant)(ref) ?? (ref.type === 'file' ? fileToProject.get(ref.id) : undefined),
        now,
      });
    },
    [user, detail, grants, isAdmin, fileToProject, now],
  );

  const toggleConnector = (id: string) => {
    setExpandedConnectors((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleProject = (projectId: string) => {
    setExpandedProjects((prev) => {
      const next = new Set(prev);
      if (next.has(projectId)) {
        next.delete(projectId);
      } else {
        next.add(projectId);
        if (!details[projectId]) void refreshDetail(projectId);
      }
      return next;
    });
  };

  const toggleDir = (key: string) => {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const openProjectGrantDialog = () => {
    if (!detail || !user) return;
    setGrantContext({
      resources: [
        {
          ref: { type: 'project', id: detail.project_id },
          projectId: detail.project_id,
          ownerId: detail.owner.user_id,
          classification: detail.project_max_classification,
          label: `项目：${detail.project_name}`,
          detail: `所有者 ${detail.owner.display_name} · 最高密级 ${detail.project_max_classification}`,
        },
      ],
      grantable: canManageProjectGrants,
      note: '将对整个项目发起授权；项目级授权覆盖项目内全部文件及后续新增文件。',
    });
  };

  const openFileGrantDialog = () => {
    if (!detail || !selectedFile || !user) return;
    setGrantContext({
      resources: [
        {
          ref: { type: 'file', id: selectedFile.file_id },
          projectId: detail.project_id,
          ownerId: detail.owner.user_id,
          classification: selectedFile.classification,
          label: `${detail.project_name} / ${selectedFile.path}`,
          detail: `所有者 ${detail.owner.display_name} · 密级 ${selectedFile.classification}`,
        },
      ],
      grantable: canManageFileGrants,
      note: '将对该文件发起授权。',
    });
  };

  const handleApplyCreated = (projectId: string) => {
    void refreshDetail(projectId, true);
    void refreshGrants();
  };

  const handleGrantCreated = (projectId: string) => {
    void refreshDetail(projectId, true);
    void refreshGrants();
  };

  const confirmDeleteProject = async () => {
    if (!detail) return;
    setDeleteProjectBusy(true);
    setDeleteProjectError(null);
    try {
      await api.deleteProject(detail.project_id);
      notify('项目已从中心删除，连接器原始数据未受影响', 'success');
      setDeleteProjectOpen(false);
      setDetails((prev) => {
        const next = { ...prev };
        delete next[detail.project_id];
        return next;
      });
      setSelection(null);
      await loadTree();
      await refreshGrants();
    } catch (err) {
      setDeleteProjectError(describeError(err));
    } finally {
      setDeleteProjectBusy(false);
    }
  };

  const confirmRevoke = async () => {
    if (!revokeTarget) return;
    setRevokeBusy(true);
    setRevokeError(null);
    try {
      await api.revokeGrant(revokeTarget.grant.grant_id);
      notify('已撤销授权', 'success');
      const projectId = selection?.projectId;
      setRevokeTarget(null);
      await refreshGrants();
      if (projectId) await refreshDetail(projectId, true);
    } catch (err) {
      setRevokeError(describeError(err));
    } finally {
      setRevokeBusy(false);
    }
  };

  const connectorById = useMemo(() => new Map(connectors.map((c) => [c.connector_id, c])), [connectors]);

  const resolveConnectorLabel = useCallback(
    (id: string, name?: string, owner?: UserRef): string => {
      const own = connectorById.get(id);
      return connectorLabel(name ?? own?.name, owner ?? own?.owner);
    },
    [connectorById],
  );

  // 连接器 → 项目 分组：优先连接器名称+所有者（来自 /connectors/list 或 /search 补充字段），无名称时回退“未命名连接器”。
  const connectorGroups = useMemo(() => {
    const connectorIds = new Set<string>();
    for (const c of connectors) connectorIds.add(c.connector_id);
    for (const p of projects) connectorIds.add(p.connector_id);
    const connectorMap = new Map(connectors.map((c) => [c.connector_id, c]));
    return [...connectorIds]
      .map((id) => {
        const conn = connectorMap.get(id);
        const items = projects.filter((p) => p.connector_id === id).sort((a, b) => (a.project_name < b.project_name ? -1 : 1));
        const online = items.length > 0 ? items[0].connector_online : conn?.online ?? false;
        const projectName = items.find((p) => p.connector_name)?.connector_name;
        const projectOwner = items.find((p) => p.connector_owner)?.connector_owner;
        const name = conn?.name ?? projectName;
        const owner = conn?.owner ?? projectOwner;
        const label = connectorLabel(name, owner);
        return { id, conn, items, online, label };
      })
      .sort((a, b) => a.label.localeCompare(b.label, 'zh-CN') || a.id.localeCompare(b.id));
  }, [connectors, projects]);

  const renderGrantsList = () => {
    return (
      <div className="resource-grants" data-testid="resource-grants">
        {resourceGrants.length === 0 ? (
          <div className="muted small">该资源暂无授权记录。</div>
        ) : (
          resourceGrants.map((g) => {
            const subj = subjectDisplay(g.subject);
            const revocable = canRevokeInManage(g);
            const canAct = g.state === 'pending' || g.state === 'active';
            return (
              <div
                className="mini-grant"
                key={g.grant_id}
                data-testid={`resource-grant-${g.grant_id}`}
                data-grant-state={g.state}
              >
                <div className="mini-grant-main">
                  <Badge tone={grantStateTone(g.state)}>{grantStateLabel(g.state)}</Badge>
                  <Badge tone={actionTone(g.action)}>{grantActionLabel(g.action)}</Badge>
                  <span className="mini-grant-subject" title={subj.raw}>
                    {subj.unresolved ? subj.name : `${subj.kind === 'group' ? '组' : '用户'}：${subj.name}`}
                  </span>
                  <span className="mini-grant-purpose" title={g.purpose}>
                    {truncate(g.purpose, 80)}
                  </span>
                  <span className="muted small">
                    {g.state === 'pending' ? '待审批截止' : '到期'} {formatDateTime(g.expires_at)}
                  </span>
                </div>
                {canAct && revocable ? (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => {
                      setRevokeError(null);
                      setRevokeTarget({
                        grant: g,
                        label: `${g.subject.type === 'user' && g.subject.id === meId ? '撤回申请' : '撤销授权'}：${grantActionLabel(g.action)} · ${subj.name}`,
                      });
                    }}
                    data-testid={`revoke-grant-${g.grant_id}`}
                  >
                    {g.state === 'pending' && g.subject.type === 'user' && g.subject.id === meId ? '撤回申请' : '撤销'}
                  </button>
                ) : null}
                {canAct && !revocable && g.state === 'pending' && detail && detail.owner.user_id === meId ? (
                  <Link to="/todos" className="btn btn-secondary btn-sm" data-testid="goto-todos-link">
                    去待办审批
                  </Link>
                ) : null}
              </div>
            );
          })
        )}
      </div>
    );
  };

  return (
    <div className="page" data-testid="manage-page">
      <PageHeader
        title="数据管理"
        description="按连接器、项目和文件树浏览可见资源，查看详情并管理摘要、标签、发现性与授权。所有者或管理员可删除项目在中心的目录与检索索引；连接器上的原始数据不受影响。"
        actions={
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => {
              void loadTree();
              if (selection) void refreshDetail(selection.projectId, true);
              void refreshGrants();
            }}
            data-testid="manage-refresh"
          >
            刷新
          </button>
        }
      />

      {linkError ? (
        <InlineAlert kind="error" testId="manage-link-error">
          无法打开指定项目：{linkError}
        </InlineAlert>
      ) : null}

      {treeLoading ? (
        <Loading label="正在加载连接器与项目…" />
      ) : treeError ? (
        <ErrorState title="无法加载管理数据" message={treeError} onRetry={() => void loadTree()} testId="manage-error" />
      ) : (
        <div className="manage-layout">
          <aside className="card manage-sidebar" data-testid="manage-tree">
            <div className="manage-sidebar-title">
              <span>连接器 / 项目 / 文件</span>
              <span className="muted small">{projects.length} 个项目</span>
            </div>
            {connectorGroups.length === 0 ? (
              <EmptyState
                testId="manage-tree-empty"
                title="暂无可管理项目"
                description="当前没有你可见的项目。数据所有者接入项目后，项目会按连接器分组出现在这里。"
              />
            ) : (
              <div className="tree-root">
                {connectorGroups.map(({ id, items, online, label }) => {
                  const expanded = expandedConnectors.has(id);
                  return (
                    <div className="tree-group" key={id}>
                      <button
                        type="button"
                        className="tree-connector"
                        onClick={() => toggleConnector(id)}
                        aria-expanded={expanded}
                        data-testid={`tree-connector-${id}`}
                        title={`连接器 ID：${id}`}
                      >
                        <span className="tree-caret">{expanded ? '▾' : '▸'}</span>
                        <span className="tree-connector-name" data-testid="tree-connector-name">{label}</span>
                        <Badge tone={online ? 'green' : 'red'}>{online ? '在线' : '离线'}</Badge>
                        <span className="tree-count">{items.length}</span>
                      </button>
                      {expanded ? (
                        items.length === 0 ? (
                          <div className="tree-hint">该连接器下暂无可管理项目</div>
                        ) : (
                          items.map((project) => {
                            const pExpanded = expandedProjects.has(project.project_id);
                            const d = details[project.project_id];
                            const isSelected = selection?.projectId === project.project_id;
                            return (
                              <div className="tree-project-wrap" key={project.project_id}>
                                <div
                                  className={`tree-project-row ${isSelected ? 'selected' : ''}`}
                                  data-testid={`tree-project-row-${project.project_id}`}
                                >
                                  <button
                                    type="button"
                                    className="tree-caret-btn"
                                    onClick={() => toggleProject(project.project_id)}
                                    aria-label={pExpanded ? '折叠项目' : '展开项目'}
                                    aria-expanded={pExpanded}
                                    data-testid={`tree-project-toggle-${project.project_id}`}
                                  >
                                    {pExpanded ? '▾' : '▸'}
                                  </button>
                                  <button
                                    type="button"
                                    className="tree-project-name"
                                    onClick={() => selectProject(project.project_id)}
                                    data-testid={`tree-project-${project.project_id}`}
                                    title={project.project_name}
                                  >
                                    {project.project_name}
                                  </button>
                                  <span className={`tree-cls tree-cls-${project.project_max_classification}`}>
                                    {project.project_max_classification}
                                  </span>
                                  {project.connector_online ? null : <span className="tree-flag tree-flag-offline">离线</span>}
                                </div>
                                {pExpanded ? (
                                  <div className="tree-files" data-testid={`tree-files-${project.project_id}`}>
                                    {!d ? (
                                      <div className="tree-hint">正在加载文件…</div>
                                    ) : d.files.length === 0 ? (
                                      <div className="tree-hint">无可见文件</div>
                                    ) : (
                                      <FileTree
                                        node={buildFileTree(d.files)}
                                        projectId={project.project_id}
                                        selectedFileId={selection?.type === 'file' ? selection.fileId : undefined}
                                        collapsedDirs={collapsedDirs}
                                        onToggleDir={toggleDir}
                                        onSelectFile={(f) => selectFile(project.project_id, f.file_id)}
                                        depth={1}
                                      />
                                    )}
                                  </div>
                                ) : null}
                              </div>
                            );
                          })
                        )
                      ) : null}
                    </div>
                  );
                })}
              </div>
            )}
          </aside>

          <section className="card manage-detail" data-testid="detail-panel">
            {!selection ? (
              <EmptyState
                testId="manage-no-selection"
                title="从左侧选择项目或文件"
                description="展开连接器与项目，查看项目详情、文件树、摘要/标签/发现性编辑与授权管理；也可在发现页点击“跳转管理”。"
              />
            ) : !detail && detailLoading ? (
              <Loading label="正在加载项目详情…" />
            ) : !detail && detailError ? (
              <ErrorState
                title="无法加载项目详情"
                message={detailError}
                onRetry={() => selectedProjectId && void refreshDetail(selectedProjectId)}
                testId="manage-detail-error"
              />
            ) : detail && selectedFile ? (
              <div className="file-detail" data-testid="file-detail">
                <div className="detail-breadcrumb">
                  <button type="button" className="breadcrumb-link" onClick={() => selectProject(detail.project_id)} data-testid="back-to-project">
                    ← {detail.project_name}
                  </button>
                  <span className="breadcrumb-sep">/</span>
                  <span className="breadcrumb-current">{selectedFile.path}</span>
                </div>
                <div className="detail-title-row">
                  <div>
                    <h2 className="detail-title">{selectedFile.path}</h2>
                    <div className="detail-badges">
                      <Badge tone={selectedFile.classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(selectedFile.classification)}>
                        {selectedFile.classification}
                      </Badge>
                      <Badge tone={selectedFile.discoverability === 'hidden' ? 'red' : selectedFile.discoverability === 'restricted' ? 'amber' : 'green'}>
                        {discoverabilityLabel(selectedFile.discoverability)}
                      </Badge>
                      {(() => {
                        const st = effectiveAccessStatus(selectedFile, meId, detail.owner.user_id);
                        return (
                          <Badge tone={statusTone(st)} testId="file-access-status">
                            访问状态：{accessStatusLabel(st)}
                          </Badge>
                        );
                      })()}
                      {detail.connector_online ? null : <Badge tone="red">连接器离线</Badge>}
                    </div>
                  </div>
                  <div className="detail-actions">
                    <FileAccessActions
                      file={selectedFile}
                      ownerId={detail.owner.user_id}
                      onApply={(target) => setApplyTarget(target)}
                    />
                    {filePerms.summaryTags ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => setEditFileId(selectedFile.file_id)}
                        data-testid="edit-file-btn"
                      >
                        编辑文件
                      </button>
                    ) : null}
                    {canManageFileGrants ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={openFileGrantDialog}
                        data-testid="grant-file-btn"
                      >
                        授权
                      </button>
                    ) : null}
                  </div>
                </div>

                {!detail.connector_online ? (
                  <InlineAlert kind="warning" testId="file-offline-alert">
                    连接器离线：可以查看描述符与申请/管理授权，但暂时不能下载原文或重新接入更新。
                  </InlineAlert>
                ) : null}

                <div className="detail-meta-grid">
                  <div>
                    <span className="meta-label">所属项目</span>
                    <span className="meta-value">{detail.project_name}</span>
                  </div>
                  <div>
                    <span className="meta-label">所有者</span>
                    <span className="meta-value">{detail.owner.display_name}</span>
                  </div>
                  <div>
                    <span className="meta-label">密级</span>
                    <span className="meta-value">{classificationTitle(selectedFile.classification)}</span>
                  </div>
                  <div>
                    <span className="meta-label">发现性</span>
                    <span className="meta-value">{discoverabilityLabel(selectedFile.discoverability)}</span>
                  </div>
                  <div>
                    <span className="meta-label">更新时间</span>
                    <span className="meta-value">{formatDateTime(selectedFile.updated_at)}</span>
                  </div>
                </div>

                <TechDetails testId="file-technical-details" summary="技术详情（项目/文件/连接器 ID 与内容 SHA-256）">
                  <TechField label="项目 ID" value={detail.project_id} copyValue={detail.project_id} testId="file-tech-project-id" />
                  <TechField label="文件 ID" value={selectedFile.file_id} copyValue={selectedFile.file_id} testId="file-tech-id" />
                  <TechField
                    label="内容 SHA-256"
                    value={selectedFile.content_hash}
                    copyValue={selectedFile.content_hash}
                    testId="file-tech-sha"
                  />
                  <TechField label="连接器 ID" value={detail.connector_id} copyValue={detail.connector_id} testId="file-tech-connector-id" />
                </TechDetails>

                <section className="detail-section">
                  <h4>文件摘要</h4>
                  <p className="pre-wrap" data-testid="file-detail-summary">
                    {selectedFile.summary}
                  </p>
                </section>

                <section className="detail-section">
                  <div className="detail-section-head">
                    <h4>该文件的授权（含项目级覆盖）</h4>
                    <Link to="/grants" className="link small">
                      全部授权
                    </Link>
                  </div>
                  {renderGrantsList()}
                </section>
                <div className="muted small" data-testid="no-delete-note">
                  文件不支持单独删除；文件从接入快照移除后自动隐藏，历史版本与授权保留。
                </div>
              </div>
            ) : detail ? (
              <div className="project-detail" data-testid="project-detail">
                <div className="detail-title-row">
                  <div>
                    <h2 className="detail-title" data-testid="detail-project-name">
                      {detail.project_name}
                    </h2>
                    <div className="detail-badges">
                      <Badge tone={detail.project_max_classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(detail.project_max_classification)}>
                        最高密级 {detail.project_max_classification}
                      </Badge>
                      <Badge tone={detail.discoverability === 'hidden' ? 'red' : detail.discoverability === 'restricted' ? 'amber' : 'green'} testId="project-discoverability">
                        发现性：{discoverabilityLabel(detail.discoverability)}
                      </Badge>
                      <Badge tone={detail.connector_online ? 'green' : 'red'} testId="project-connector-online">
                        连接器{detail.connector_online ? '在线' : '离线'}
                      </Badge>
                      {(() => {
                        const summary = accessSummaryOf(detail, meId);
                        return (
                          <Badge tone={summary === 'direct' ? 'green' : summary === 'partial' ? 'amber' : 'gray'} testId="project-access-summary">
                            访问状态：{accessSummaryLabel(summary)}
                          </Badge>
                        );
                      })()}
                    </div>
                  </div>
                  <div className="detail-actions">
                    {projectPerms.summaryTags ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => setEditProjectOpen(true)}
                        data-testid="edit-project-btn"
                      >
                        编辑项目
                      </button>
                    ) : null}
                    {isOwner(detail, meId) || isAdmin ? (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={() => {
                          setDeleteProjectError(null);
                          setDeleteProjectOpen(true);
                        }}
                        data-testid="delete-project-btn"
                      >
                        删除项目
                      </button>
                    ) : null}
                    {canManageProjectGrants ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={openProjectGrantDialog}
                        data-testid="grant-project-btn"
                      >
                        授权
                      </button>
                    ) : null}
                    {!isOwner(detail, meId) && detail.project_max_classification === 'L2' ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() =>
                          setApplyTarget({
                            resources: [{ type: 'project', id: detail.project_id }],
                            label: `项目：${detail.project_name}（全部文件）`,
                            classifications: [detail.project_max_classification],
                            ownerId: detail.owner.user_id,
                          })
                        }
                        data-testid="apply-project-btn"
                      >
                        申请访问
                      </button>
                    ) : null}
                    <Link
                      to={`/discover?project_name=${encodeURIComponent(detail.project_name)}`}
                      className="btn btn-ghost btn-sm"
                      data-testid="view-in-discover-link"
                    >
                      在发现页查看
                    </Link>
                  </div>
                </div>

                {!detail.connector_online ? (
                  <InlineAlert kind="warning" testId="project-offline-alert">
                    连接器离线：可查看描述符与申请/管理授权，但暂时不能下载原文或重新接入更新。
                  </InlineAlert>
                ) : null}

                <div className="detail-meta-grid">
                  <div>
                    <span className="meta-label">所有者</span>
                    <span className="meta-value">
                      {detail.owner.display_name}
                      {isOwner(detail, meId) ? '（我）' : ''}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">连接器</span>
                    <span className="meta-value" title={`连接器 ID：${detail.connector_id}`} data-testid="project-connector-label">
                      {resolveConnectorLabel(detail.connector_id, detail.connector_name, detail.connector_owner)}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">更新时间</span>
                    <span className="meta-value">{formatDateTime(detail.updated_at)}</span>
                  </div>
                  <div>
                    <span className="meta-label">发现性</span>
                    <span className="meta-value">{discoverabilityLabel(detail.discoverability)}</span>
                  </div>
                  <div>
                    <span className="meta-label">可见文件数</span>
                    <span className="meta-value">{detail.files.length}</span>
                  </div>
                </div>

                <TechDetails testId="project-technical-details" summary="技术详情（项目/连接器 ID）">
                  <TechField label="项目 ID" value={detail.project_id} copyValue={detail.project_id} testId="project-tech-id" />
                  <TechField label="连接器 ID" value={detail.connector_id} copyValue={detail.connector_id} testId="project-tech-connector-id" />
                </TechDetails>

                <section className="detail-section">
                  <h4>项目摘要</h4>
                  <p className="pre-wrap" data-testid="project-detail-summary">
                    {detail.project_summary}
                  </p>
                  {detail.tags.length > 0 ? (
                    <div className="tag-row" data-testid="project-detail-tags">
                      {detail.tags.map((tag, i) => (
                        <span className="tag" key={`${tag}-${i}`}>
                          #{tag}
                        </span>
                      ))}
                    </div>
                  ) : (
                    <span className="muted small">无业务标签</span>
                  )}
                </section>

                <section className="detail-section">
                  <div className="detail-section-head">
                    <h4>可见文件（{detail.files.length}）</h4>
                    <span className="muted small">点击文件查看详情；展开左侧文件树可折叠目录</span>
                  </div>
                  {detail.files.length === 0 ? (
                    <div className="muted">当前没有可见文件（例如文件已从快照移除或对当前账号不可见）。</div>
                  ) : (
                    <div className="file-table" data-testid="project-files">
                      {detail.files.map((file) => {
                        const status = effectiveAccessStatus(file, meId, detail.owner.user_id);
                        return (
                          <div className="file-row" key={file.file_id} data-testid={`project-file-row-${file.file_id}`}>
                            <div className="file-row-main">
                              <button
                                type="button"
                                className="file-path file-link"
                                onClick={() => selectFile(detail.project_id, file.file_id)}
                                data-testid={`project-file-link-${file.file_id}`}
                              >
                                {file.path}
                              </button>
                              <div className="file-row-badges">
                                <Badge tone={file.classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(file.classification)}>
                                  {file.classification}
                                </Badge>
                                <Badge tone={file.discoverability === 'hidden' ? 'red' : file.discoverability === 'restricted' ? 'amber' : 'gray'}>
                                  {discoverabilityLabel(file.discoverability)}
                                </Badge>
                                <Badge tone={statusTone(status)} testId={`project-file-access-${file.file_id}`}>
                                  {accessStatusLabel(status)}
                                </Badge>
                              </div>
                              <p className="file-summary">{file.summary}</p>
                              <div className="file-meta">
                                <span>更新于 {formatDateTime(file.updated_at)}</span>
                                <span title={file.content_hash}>SHA-256 {file.content_hash.slice(0, 12)}…</span>
                              </div>
                            </div>
                            <div className="file-row-side">
                              <FileAccessActions
                                file={file}
                                ownerId={detail.owner.user_id}
                                onApply={(target) => setApplyTarget(target)}
                              />
                              {canEditFile(grants, user, detail, file, now).summaryTags ? (
                                <button
                                  type="button"
                                  className="btn btn-secondary btn-sm"
                                  onClick={() => setEditFileId(file.file_id)}
                                  data-testid={`edit-file-row-${file.file_id}`}
                                >
                                  编辑
                                </button>
                              ) : null}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </section>

                <section className="detail-section">
                  <div className="detail-section-head">
                    <h4>项目级授权</h4>
                    <Link to="/grants" className="link small">
                      全部授权
                    </Link>
                  </div>
                  {renderGrantsList()}
                  <div className="muted small">文件级授权请在文件详情中查看；项目级授权自动覆盖项目内全部文件。</div>
                </section>
                <div className="muted small" data-testid="no-delete-note">
                  删除项目只清除中心目录、检索索引与关联授权，不删除连接器上的原始数据；审计记录保留。
                </div>
              </div>
            ) : null}
          </section>
        </div>
      )}

      {editProjectOpen && detail ? (
        <EditProjectModal
          project={detail}
          perms={projectPerms}
          onClose={() => setEditProjectOpen(false)}
          onSaved={(updated) => {
            setDetails((prev) => ({ ...prev, [updated.project_id]: updated }));
            void loadTree();
          }}
        />
      ) : null}

      {editFileId && detail && selectedFile && editFileId === selectedFile.file_id ? (
        <EditFileModal
          file={selectedFile}
          project={detail}
          perms={filePerms}
          onClose={() => setEditFileId(null)}
          onSaved={(updated) => {
            setDetails((prev) => {
              const d = prev[detail.project_id];
              if (!d) return prev;
              return {
                ...prev,
                [detail.project_id]: {
                  ...d,
                  files: d.files.map((f) => (f.file_id === updated.file_id ? updated : f)),
                },
              };
            });
            void loadTree();
          }}
        />
      ) : null}

      {applyTarget && user && selection ? (
        <ApplyAccessDialog
          target={applyTarget}
          me={user}
          onClose={() => setApplyTarget(null)}
          onCreated={() => handleApplyCreated(selection.projectId)}
        />
      ) : null}

      {grantContext && user ? (
        <CreateGrantDialog
          me={user}
          isAdmin={isAdmin}
          fixed={grantContext}
          onClose={() => setGrantContext(null)}
          onCreated={() => {
            if (selection) handleGrantCreated(selection.projectId);
          }}
        />
      ) : null}

      {deleteProjectOpen && detail ? (
        <ConfirmDialog
          title="确认删除项目"
          message={
            <>
              <p>
                将从中心删除项目“{detail.project_name}”及其文件、历史版本、检索索引、关联授权与未核销 ticket。
              </p>
              <p className="muted small">
                连接器上的原始数据不会被删除；删除后可重新接入该项目。该操作不可恢复，会写入审计。
              </p>
            </>
          }
          confirmLabel="确认删除"
          tone="danger"
          busy={deleteProjectBusy}
          error={deleteProjectError}
          onCancel={() => {
            if (!deleteProjectBusy) {
              setDeleteProjectOpen(false);
              setDeleteProjectError(null);
            }
          }}
          onConfirm={() => void confirmDeleteProject()}
          testId="delete-project-dialog"
        />
      ) : null}

      {revokeTarget ? (
        <ConfirmDialog
          title={revokeTarget.label.startsWith('撤回') ? '确认撤回申请' : '确认撤销授权'}
          message={
            <>
              <p>
                {revokeTarget.label}。
              </p>
              <p className="muted small">
                撤销后立即生效：受益人或组成员将立即失去对应访问权；已签发的取数凭证在核销时也会被拒绝。该操作会写入审计。
              </p>
            </>
          }
          confirmLabel={revokeTarget.label.startsWith('撤回') ? '确认撤回' : '确认撤销'}
          tone="danger"
          busy={revokeBusy}
          error={revokeError}
          onCancel={() => {
            if (!revokeBusy) {
              setRevokeTarget(null);
              setRevokeError(null);
            }
          }}
          onConfirm={() => void confirmRevoke()}
          testId="revoke-dialog"
        />
      ) : null}
    </div>
  );
}

function isOwner(detail: ProjectDetail, meId: string | undefined): boolean {
  return !!meId && detail.owner.user_id === meId;
}
