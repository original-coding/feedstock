// 授权列表/过滤、主动授权、撤销与状态展示。范围由服务端控制（admin 全部；其他人按参与关系）。
// 主筛选使用业务条件与资源选择器；原始资源/主体 ID 收进可折叠的“高级筛选（按 ID）”。
import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from '../components/Toast';
import { CreateGrantDialog } from '../components/GrantDialogs';
import { GrantCard } from '../components/GrantCard';
import {
  ConfirmDialog,
  EmptyState,
  ErrorState,
  InlineAlert,
  Loading,
  PageHeader,
} from '../components/ui';
import { grantActionLabel, subjectDisplay } from '../lib/format';
import { grantProjectIdLookup, isGrantResourceOwner, resolveGrantResources } from '../lib/grantResources';
import { canApproveGrant, canRevokeGrant, type GrantView } from '../lib/permissions';
import { describeError } from '../lib/problem';
import { Link } from '../router/router';
import type {
  FileDetail,
  Grant,
  GrantAction,
  GrantFilters,
  GrantState,
  ProjectCard,
  ResourceType,
  SubjectType,
} from '../types';

interface FilterState {
  state: '' | GrantState;
  action: '' | GrantAction;
  resource_type: '' | ResourceType;
  resource_id: string;
  subject_type: '' | SubjectType;
  subject_id: string;
}

const EMPTY_FILTERS: FilterState = {
  state: '',
  action: '',
  resource_type: '',
  resource_id: '',
  subject_type: '',
  subject_id: '',
};

const STATE_OPTIONS: GrantState[] = ['pending', 'active', 'rejected', 'revoked', 'expired'];
const ACTION_OPTIONS: GrantAction[] = ['view', 'fetch_raw', 'manage_grants'];
const RESOURCE_OPTIONS: ResourceType[] = ['project', 'file'];
const SUBJECT_OPTIONS: SubjectType[] = ['user', 'group'];

function toApiFilters(f: FilterState): GrantFilters {
  const out: GrantFilters = {};
  if (f.state) out.state = f.state;
  if (f.action) out.action = f.action;
  if (f.resource_type) out.resource_type = f.resource_type;
  if (f.resource_id.trim()) out.resource_id = f.resource_id.trim();
  if (f.subject_type) out.subject_type = f.subject_type;
  if (f.subject_id.trim()) out.subject_id = f.subject_id.trim();
  return out;
}

export function GrantsPage() {
  const { api, user, isAdmin } = useAuth();
  const { notify } = useToast();
  const [filters, setFilters] = useState<FilterState>({ ...EMPTY_FILTERS });
  const [applied, setApplied] = useState<FilterState>({ ...EMPTY_FILTERS });
  const [grants, setGrants] = useState<Grant[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  // 区分“高级 ID 条件”与“选择器条件”（两者都写入 resource_id）：只有高级条件才自动展开并提示。
  const [advancedIdDraft, setAdvancedIdDraft] = useState(false);
  const [advancedApplied, setAdvancedApplied] = useState(false);

  // 资源选择器：仅加载可见项目；文件在选中项目后按需加载详情。
  const [pickerProjects, setPickerProjects] = useState<ProjectCard[]>([]);
  const [pickerLoading, setPickerLoading] = useState(true);
  const [pickerError, setPickerError] = useState<string | null>(null);
  const [pickerProjectId, setPickerProjectId] = useState('');
  const [pickerFiles, setPickerFiles] = useState<FileDetail[]>([]);
  const [pickerFilesLoading, setPickerFilesLoading] = useState(false);
  const [pickerFilesError, setPickerFilesError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<Grant | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const load = useCallback(
    async (f: FilterState) => {
      setLoading(true);
      setError(null);
      try {
        setGrants(await api.listGrants(toApiFilters(f)));
      } catch (err) {
        setError(describeError(err));
        setGrants([]);
      } finally {
        setLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    void load(applied);
  }, [load, applied]);

  // 资源选择器的可见项目列表（用于按项目/文件筛选；不用于解析授权名称）。
  useEffect(() => {
    let cancelled = false;
    setPickerLoading(true);
    setPickerError(null);
    api
      .search({ page: 1, page_size: 200 })
      .then((page) => {
        if (!cancelled) setPickerProjects(page.items);
      })
      .catch(() => {
        if (!cancelled) {
          setPickerProjects([]);
          setPickerError('无法加载可见项目列表；可使用高级筛选（按 ID）');
        }
      })
      .finally(() => {
        if (!cancelled) setPickerLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [api]);

  const loadPickerFiles = useCallback(
    async (projectId: string) => {
      if (!projectId) {
        setPickerFiles([]);
        setPickerFilesError(null);
        return;
      }
      setPickerFilesLoading(true);
      setPickerFilesError(null);
      try {
        const detail = await api.getProject(projectId);
        setPickerFiles(detail.files);
      } catch (err) {
        setPickerFiles([]);
        setPickerFilesError(describeError(err));
      } finally {
        setPickerFilesLoading(false);
      }
    },
    [api],
  );

  const selectedProjectId = useMemo(() => {
    if (filters.resource_type === 'project' && filters.resource_id) {
      return pickerProjects.some((p) => p.project_id === filters.resource_id) ? filters.resource_id : '';
    }
    return pickerProjectId;
  }, [filters.resource_type, filters.resource_id, pickerProjectId, pickerProjects]);

  const selectedFileId = useMemo(
    () => (pickerFiles.some((f) => f.file_id === filters.resource_id) ? filters.resource_id : ''),
    [pickerFiles, filters.resource_id],
  );

  const onProjectChange = (projectId: string) => {
    setPickerProjectId(projectId);
    setPickerFiles([]);
    setPickerFilesError(null);
    setAdvancedIdDraft(false);
    if (!projectId) {
      setFilters((f) => ({ ...f, resource_id: '' }));
      return;
    }
    if (filters.resource_type === 'file') {
      setFilters((f) => ({ ...f, resource_id: '' }));
      void loadPickerFiles(projectId);
    } else {
      setFilters((f) => ({ ...f, resource_type: 'project', resource_id: projectId }));
    }
  };

  const onResourceTypeChange = (type: '' | ResourceType) => {
    setAdvancedIdDraft(false);
    if (type === 'file') {
      setPickerFiles([]);
      setPickerFilesError(null);
      setFilters((f) => ({ ...f, resource_type: 'file', resource_id: '' }));
      if (pickerProjectId) void loadPickerFiles(pickerProjectId);
      return;
    }
    if (type === 'project') {
      setFilters((f) => ({ ...f, resource_type: 'project', resource_id: pickerProjectId }));
      return;
    }
    setPickerProjectId('');
    setPickerFiles([]);
    setPickerFilesError(null);
    setFilters((f) => ({ ...f, resource_type: '', resource_id: '' }));
  };

  const onFileChange = (fileId: string) => {
    setAdvancedIdDraft(false);
    setFilters((f) => ({ ...f, resource_type: 'file', resource_id: fileId }));
  };

  const submitFilters = (event: FormEvent) => {
    event.preventDefault();
    const useAdvanced = advancedIdDraft || !!filters.subject_id.trim();
    setAdvancedApplied(useAdvanced);
    if (useAdvanced) setAdvancedOpen(true);
    setApplied({ ...filters });
  };

  const resetFilters = () => {
    setFilters({ ...EMPTY_FILTERS });
    setApplied({ ...EMPTY_FILTERS });
    setPickerProjectId('');
    setPickerFiles([]);
    setPickerFilesError(null);
    setAdvancedOpen(false);
    setAdvancedIdDraft(false);
    setAdvancedApplied(false);
  };

  const clearIdFilters = () => {
    setFilters((f) => ({ ...f, resource_id: '', subject_id: '' }));
    setApplied((f) => ({ ...f, resource_id: '', subject_id: '' }));
    setPickerProjectId('');
    setPickerFiles([]);
    setPickerFilesError(null);
    setAdvancedOpen(false);
    setAdvancedIdDraft(false);
    setAdvancedApplied(false);
  };

  const now = Date.now();
  const appliedHasIdFilter = advancedApplied;

  const revokeInfo = (grant: Grant): { allowed: boolean; approver: boolean; label: string } => {
    if (!user) return { allowed: false, approver: false, label: '撤销' };
    const isResourceOwner = isGrantResourceOwner(grant, user.user_id);
    const subjectIsMe = grant.subject.type === 'user' && grant.subject.id === user.user_id;
    const approver = canApproveGrant(grant, { isResourceOwner, subjectIsMe, subjectGroupIncludesMe: false });
    const allowed = canRevokeGrant(grants as GrantView[], grant, {
      me: user,
      isAdmin,
      isResourceOwner,
      subjectIsMe,
      projectIdOf: grantProjectIdLookup(grant),
      now,
    });
    const isWithdraw =
      grant.state === 'pending' && (subjectIsMe || grant.created_by?.user_id === user.user_id);
    return { allowed, approver, label: isWithdraw ? '撤回申请' : '撤销授权' };
  };

  const submitRevoke = async () => {
    if (!revokeTarget) return;
    setRevokeBusy(true);
    setRevokeError(null);
    try {
      await api.revokeGrant(revokeTarget.grant_id);
      notify('已撤销并写入审计', 'success');
      setRevokeTarget(null);
      await load(applied);
    } catch (err) {
      setRevokeError(describeError(err));
    } finally {
      setRevokeBusy(false);
    }
  };

  const hasFilters =
    !!applied.state ||
    !!applied.action ||
    !!applied.resource_type ||
    !!applied.resource_id ||
    !!applied.subject_type ||
    !!applied.subject_id;

  return (
    <div className="page" data-testid="grants-page">
      <PageHeader
        title="授权"
        description="查看访问授权与申请的状态；资源所有者、管理员或拥有授权管理权限的人可以发起主动授权，并按规则撤销。列表范围由服务端控制。"
        actions={
          <>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setCreateOpen(true)}
              data-testid="open-grant-dialog"
            >
              + 发起授权
            </button>
            <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load(applied)} data-testid="grants-refresh">
              刷新
            </button>
          </>
        }
      />

      <form className="card filter-card" onSubmit={submitFilters} data-testid="grants-filter-form">
        <div className="filter-grid filter-grid-6">
          <label className="filter-field">
            <span>状态</span>
            <select
              className="input"
              value={filters.state}
              onChange={(e) => setFilters({ ...filters, state: e.target.value as '' | GrantState })}
              data-testid="grant-filter-state"
            >
              <option value="">全部状态</option>
              {STATE_OPTIONS.map((s) => (
                <option key={s} value={s}>
                  {s === 'pending' ? '待审批' : s === 'active' ? '生效中' : s === 'rejected' ? '已拒绝' : s === 'revoked' ? '已撤销' : '已过期'}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>动作</span>
            <select
              className="input"
              value={filters.action}
              onChange={(e) => setFilters({ ...filters, action: e.target.value as '' | GrantAction })}
              data-testid="grant-filter-action"
            >
              <option value="">全部动作</option>
              {ACTION_OPTIONS.map((a) => (
                <option key={a} value={a}>
                  {grantActionLabel(a)}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>资源类型</span>
            <select
              className="input"
              value={filters.resource_type}
              onChange={(e) => onResourceTypeChange(e.target.value as '' | ResourceType)}
              data-testid="grant-filter-resource-type"
            >
              <option value="">全部类型</option>
              {RESOURCE_OPTIONS.map((r) => (
                <option key={r} value={r}>
                  {r === 'project' ? '项目' : '文件'}
                </option>
              ))}
            </select>
          </label>
          <div className="filter-field filter-field-span-2">
            <span>资源（按可见项目/文件选择）</span>
            <div className="resource-picker">
              <select
                className="input"
                value={selectedProjectId}
                onChange={(e) => onProjectChange(e.target.value)}
                aria-label="按项目选择资源"
                data-testid="grant-filter-project"
              >
                <option value="">{pickerLoading ? '正在加载可见项目…' : '全部项目'}</option>
                {pickerProjects.map((p) => (
                  <option key={p.project_id} value={p.project_id}>
                    {p.project_name}（所有者 {p.owner.display_name}）
                  </option>
                ))}
              </select>
              {filters.resource_type === 'file' ? (
                <select
                  className="input"
                  value={selectedFileId}
                  onChange={(e) => onFileChange(e.target.value)}
                  aria-label="按文件选择资源"
                  data-testid="grant-filter-file"
                  disabled={!selectedProjectId || pickerFilesLoading}
                >
                  <option value="">
                    {!selectedProjectId ? '先选择项目' : pickerFilesLoading ? '正在加载文件…' : '全部文件'}
                  </option>
                  {pickerFiles.map((f) => (
                    <option key={f.file_id} value={f.file_id}>
                      {f.path}
                    </option>
                  ))}
                </select>
              ) : null}
            </div>
            {pickerError ? (
              <span className="field-hint" data-testid="grant-picker-error">{pickerError}</span>
            ) : pickerFilesError ? (
              <span className="field-hint" data-testid="grant-picker-file-error">无法加载文件列表：{pickerFilesError}</span>
            ) : !pickerLoading && pickerProjects.length === 0 ? (
              <span className="field-hint">当前没有可见项目；可使用高级筛选（按 ID）。</span>
            ) : null}
          </div>
          <label className="filter-field">
            <span>主体类型</span>
            <select
              className="input"
              value={filters.subject_type}
              onChange={(e) => setFilters({ ...filters, subject_type: e.target.value as '' | SubjectType })}
              data-testid="grant-filter-subject-type"
            >
              <option value="">全部主体</option>
              {SUBJECT_OPTIONS.map((s) => (
                <option key={s} value={s}>
                  {s === 'user' ? '个人' : '用户组'}
                </option>
              ))}
            </select>
          </label>
        </div>

        <div className="filter-advanced-bar">
          <button
            type="button"
            className="advanced-toggle"
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((v) => !v)}
            data-testid="grants-advanced-toggle"
          >
            {advancedOpen ? '收起高级筛选（按 ID）' : '高级筛选（按 ID）'}
          </button>
          {appliedHasIdFilter ? (
            <span className="advanced-active-note" data-testid="grants-id-filter-note">
              正在按 ID 筛选（资源 / 主体）。
              <button type="button" className="link-btn" onClick={clearIdFilters} data-testid="grants-clear-id-filters">
                清除 ID 条件
              </button>
            </span>
          ) : null}
          <span className="muted small">主流程请优先使用项目/文件选择器（最多展示 200 个可见项目）；只有不可见或已删除资源才需要按 ID 筛选。</span>
        </div>

        {advancedOpen ? (
          <div className="advanced-filters" data-testid="grants-advanced-filters">
            <div className="filter-grid filter-grid-3">
              <label className="filter-field">
                <span>资源 ID（resource_id，高级）</span>
                <input
                  className="input"
                  type="text"
                  placeholder="粘贴项目或文件 UUID（高级筛选）"
                  value={filters.resource_id}
                  onChange={(e) => {
                    const value = e.target.value;
                    setAdvancedIdDraft(value.trim().length > 0);
                    setFilters({ ...filters, resource_id: value });
                  }}
                  data-testid="grant-filter-resource-id"
                />
              </label>
              <label className="filter-field">
                <span>主体 ID（subject_id，高级）</span>
                <input
                  className="input"
                  type="text"
                  placeholder="粘贴用户或用户组 UUID（高级筛选）"
                  value={filters.subject_id}
                  onChange={(e) => setFilters({ ...filters, subject_id: e.target.value })}
                  data-testid="grant-filter-subject-id"
                />
              </label>
            </div>
            <div className="field-hint">
              选择器与资源 ID 都写入 resource_id；修改选择器会覆盖高级输入，反之亦然。主体 ID 可单独使用，或与主体类型组合。
            </div>
          </div>
        ) : null}

        <div className="filter-actions">
          <button type="submit" className="btn btn-primary btn-sm" data-testid="grants-filter-submit">
            筛选
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={resetFilters} data-testid="grants-filter-reset">
            重置
          </button>
          <span className="muted small">过滤条件同时生效；按发起时间倒序展示。</span>
        </div>
      </form>

      <div className="result-head">
        <div>
          {user ? (
            <span>
              当前账号：{user.display_name}（{user.username}）{isAdmin ? ' · 管理员可见全部授权' : ' · 仅展示与你相关的授权'}
            </span>
          ) : null}
        </div>
        {!loading && !error ? (
          <div className="result-count" data-testid="grants-count">
            共 {grants.length} 条授权
          </div>
        ) : null}
      </div>

      {loading ? <Loading label="正在加载授权列表…" /> : null}
      {error && !loading ? (
        <ErrorState title="加载授权失败" message={error} onRetry={() => void load(applied)} testId="grants-error" />
      ) : null}

      {!loading && !error && grants.length === 0 ? (
        <EmptyState
          testId="grants-empty"
          title={hasFilters ? '没有符合条件的授权' : '暂无授权记录'}
          description={
            hasFilters
              ? '当前过滤条件下没有与你相关的授权。可清除过滤条件后重试。'
              : '尚无访问申请或主动授权。普通用户可在“发现”页申请访问；资源所有者可在发现/管理页或此处主动发起授权。'
          }
          action={
            hasFilters ? (
              <button type="button" className="btn btn-secondary" onClick={resetFilters} data-testid="grants-empty-reset">
                清除过滤条件
              </button>
            ) : (
              <button type="button" className="btn btn-secondary" onClick={() => setCreateOpen(true)}>
                发起授权
              </button>
            )
          }
        />
      ) : null}

      {!loading && !error && grants.length > 0 ? (
        <div className="grant-list" data-testid="grants-list">
          {grants.map((grant) => {
            const resolved = resolveGrantResources(grant);
            const subject = subjectDisplay(grant.subject);
            const info = revokeInfo(grant);
            const canAct = grant.state === 'pending' || grant.state === 'active';
            const actions: ReactNode[] = [];
            if (grant.state === 'pending' && info.approver) {
              actions.push(
                <Link key="todo" to="/todos" className="btn btn-primary btn-sm" data-testid="grant-go-todo">
                  去待办审批
                </Link>,
              );
            } else if (canAct && info.allowed) {
              actions.push(
                <button
                  key="revoke"
                  type="button"
                  className="btn btn-danger-outline btn-sm"
                  onClick={() => {
                    setRevokeError(null);
                    setRevokeTarget(grant);
                  }}
                  data-testid="grant-revoke-btn"
                >
                  {info.label}
                </button>,
              );
            } else if (canAct && grant.state === 'active') {
              actions.push(
                <span key="note" className="muted small">
                  仅所有者/管理员/受益人或有效管理权持有者可撤销
                </span>,
              );
            }
            return (
              <GrantCard
                key={grant.grant_id}
                grant={grant}
                resolved={resolved}
                subject={subject}
                actions={actions.length > 0 ? actions : undefined}
                testId="grant-card"
              />
            );
          })}
        </div>
      ) : null}

      <InlineAlert kind="info" testId="grants-note">
        说明：授权列表按服务端范围返回（管理员全部；其他人包含创建者、资源所有者、拥有授权管理权限的人、受益人及审批人）。
        主体与资源名称由服务端按当前可见记录解析；未解析时显示“未解析/当前不可见”占位，不显示 UUID；原始 ID 与协议字段可在卡片“技术详情”中查看和复制。
        组授权对成员动态生效，离组立即失效。
      </InlineAlert>

      {createOpen && user ? (
        <CreateGrantDialog
          me={user}
          isAdmin={isAdmin}
          onClose={() => setCreateOpen(false)}
          onCreated={() => {
            void load(applied);
          }}
        />
      ) : null}

      {revokeTarget ? (
        <ConfirmDialog
          title={revokeInfo(revokeTarget).label === '撤回申请' ? '确认撤回申请' : '确认撤销授权'}
          message={
            <>
              <p>
                {revokeInfo(revokeTarget).label}：{revokeInfo(revokeTarget).label === '撤回申请' ? '撤回后该待审批申请结束。' : '撤销后立即生效，受益人或组成员将立即失去对应访问权。'}
              </p>
              <p className="muted small">
                资源：{resolveGrantResources(revokeTarget).map((r) => r.label).join('、')}
                <br />
                动作：{grantActionLabel(revokeTarget.action)} · 用途：{revokeTarget.purpose}
              </p>
            </>
          }
          confirmLabel={revokeInfo(revokeTarget).label === '撤回申请' ? '确认撤回' : '确认撤销'}
          tone="danger"
          busy={revokeBusy}
          error={revokeError}
          onCancel={() => {
            if (!revokeBusy) {
              setRevokeTarget(null);
              setRevokeError(null);
            }
          }}
          onConfirm={() => void submitRevoke()}
          testId="grant-revoke-dialog"
        />
      ) : null}
    </div>
  );
}
