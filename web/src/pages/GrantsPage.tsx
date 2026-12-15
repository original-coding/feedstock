// 授权列表/过滤、主动授权、撤销与状态展示。范围由服务端控制（admin 全部；其他人按参与关系）。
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
import { subjectDisplay } from '../lib/format';
import { canApproveGrant, canRevokeGrant, type GrantView } from '../lib/permissions';
import { describeError } from '../lib/problem';
import { loadResourceIndex, type ResourceIndex } from '../lib/resourceIndex';
import { Link } from '../router/router';
import type {
  Grant,
  GrantAction,
  GrantFilters,
  GrantState,
  Group,
  ResourceType,
  SubjectType,
  User,
} from '../types';

interface FilterState {
  state: '' | GrantState;
  action: '' | GrantAction;
  resource_type: '' | ResourceType;
  resource_id: string;
  subject_type: '' | SubjectType;
}

const EMPTY_FILTERS: FilterState = {
  state: '',
  action: '',
  resource_type: '',
  resource_id: '',
  subject_type: '',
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
  return out;
}

export function GrantsPage() {
  const { api, user, isAdmin } = useAuth();
  const { notify } = useToast();
  const [filters, setFilters] = useState<FilterState>({ ...EMPTY_FILTERS });
  const [applied, setApplied] = useState<FilterState>({ ...EMPTY_FILTERS });
  const [grants, setGrants] = useState<Grant[]>([]);
  const [index, setIndex] = useState<ResourceIndex | null>(null);
  const [groups, setGroups] = useState<Group[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<Grant | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const load = useCallback(
    async (f: FilterState) => {
      setLoading(true);
      setError(null);
      try {
        const list = await api.listGrants(toApiFilters(f));
        const [idx, groupList, userList] = await Promise.all([
          loadResourceIndex(api, list, user ?? undefined),
          api.listGroups().catch(() => [] as Group[]),
          isAdmin ? api.listUsers().catch(() => [] as User[]) : Promise.resolve([] as User[]),
        ]);
        setGrants(list);
        setIndex(idx);
        setGroups(groupList);
        setUsers(userList);
      } catch (err) {
        setError(describeError(err));
        setGrants([]);
      } finally {
        setLoading(false);
      }
    },
    [api, isAdmin, user],
  );

  useEffect(() => {
    void load(applied);
  }, [load, applied]);

  const groupsMap = useMemo(() => new Map(groups.map((g) => [g.group_id, g])), [groups]);
  const usersMap = useMemo(() => new Map(users.map((u) => [u.user_id, u])), [users]);

  const submitFilters = (event: FormEvent) => {
    event.preventDefault();
    setApplied({ ...filters });
  };

  const resetFilters = () => {
    setFilters({ ...EMPTY_FILTERS });
    setApplied({ ...EMPTY_FILTERS });
  };

  const now = Date.now();

  const revokeInfo = (grant: Grant): { allowed: boolean; approver: boolean; label: string } => {
    if (!user || !index) return { allowed: false, approver: false, label: '撤销' };
    const resolved = grant.resources.map((r) => index.resolve(r));
    const isResourceOwner = resolved.length > 0 && resolved.every((r) => r.resolved && r.ownerId === user.user_id);
    const subjectIsMe = grant.subject.type === 'user' && grant.subject.id === user.user_id;
    const approver = canApproveGrant(grant, { isResourceOwner, subjectIsMe, subjectGroupIncludesMe: false });
    const allowed = canRevokeGrant(grants as GrantView[], grant, {
      me: user,
      isAdmin,
      isResourceOwner,
      subjectIsMe,
      projectIdOf: index.projectIdOf,
      now,
    });
    const isWithdraw = grant.state === 'pending' && subjectIsMe;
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
    !!applied.state || !!applied.action || !!applied.resource_type || !!applied.resource_id || !!applied.subject_type;

  return (
    <div className="page" data-testid="grants-page">
      <PageHeader
        title="授权"
        description="查看访问授权与申请的状态；资源所有者、管理员或有效 manage_grants 持有者可发起主动授权，并按规则撤销。列表范围由服务端控制。"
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
        <div className="filter-grid filter-grid-5">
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
                  {a === 'view' ? '查看描述符' : a === 'fetch_raw' ? '获取原文' : '管理授权'}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>资源类型</span>
            <select
              className="input"
              value={filters.resource_type}
              onChange={(e) => setFilters({ ...filters, resource_type: e.target.value as '' | ResourceType })}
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
          <label className="filter-field">
            <span>资源 ID（可选）</span>
            <input
              className="input"
              type="text"
              placeholder="项目或文件 UUID"
              value={filters.resource_id}
              onChange={(e) => setFilters({ ...filters, resource_id: e.target.value })}
              data-testid="grant-filter-resource-id"
            />
          </label>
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
        <div className="filter-actions">
          <button type="submit" className="btn btn-primary btn-sm" data-testid="grants-filter-submit">
            筛选
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={resetFilters} data-testid="grants-filter-reset">
            重置
          </button>
          <span className="muted small">过滤条件按 AND 组合；按发起时间倒序展示。</span>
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

      {!loading && !error && grants.length > 0 && index ? (
        <div className="grant-list" data-testid="grants-list">
          {grants.map((grant) => {
            const resolved = grant.resources.map((r) => index.resolve(r));
            const subject = subjectDisplay(grant.subject, usersMap, groupsMap);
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
        说明：授权列表按服务端范围返回（管理员全部；其他人包含创建者、资源所有者、有效 manage_grants 持有者、受益人及审批人）。
        非管理员无法列出全部用户，用户主体可能显示为用户 ID；组主体显示组名。组授权对成员动态生效，离组立即失效。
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
                资源：{revokeTarget.resources.map((r) => index?.resolve(r).label ?? r.id).join('、')}
                <br />
                动作：{revokeTarget.action} · 用途：{revokeTarget.purpose}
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
