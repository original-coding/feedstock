// 审计查询：过滤 + 分页表格，展示全部约定字段；查询范围由服务端按调用方权限控制。
import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import {
  Badge,
  EmptyState,
  ErrorState,
  Loading,
  PageHeader,
  Pagination,
  type BadgeTone,
} from '../components/ui';
import {
  AUDIT_ACTIONS,
  RESOURCE_TYPES,
  actorTypeLabel,
  auditActionLabel,
  decisionLabel,
  formatDateTimeSeconds,
  formatNetwork,
  resourceTypeLabel,
} from '../lib/format';
import { describeError } from '../lib/problem';
import { toIsoFromLocalInput } from '../lib/validation';
import type { AuditDecision, AuditEvent, AuditFilters, AuditPage as AuditPageData } from '../types';

interface AuditFormState {
  action: string;
  actor_id: string;
  resource_type: string;
  resource_id: string;
  decision: '' | AuditDecision;
  from: string;
  to: string;
  page_size: number;
}

const EMPTY_FORM: AuditFormState = {
  action: '',
  actor_id: '',
  resource_type: '',
  resource_id: '',
  decision: '',
  from: '',
  to: '',
  page_size: 50,
};

const DECISIONS: AuditDecision[] = ['allow', 'deny', 'pending', 'recorded', 'expired'];
const PAGE_SIZE_OPTIONS = [20, 50, 100];

function decisionTone(decision: AuditDecision): BadgeTone {
  switch (decision) {
    case 'allow':
      return 'green';
    case 'deny':
      return 'red';
    case 'pending':
      return 'amber';
    case 'recorded':
      return 'blue';
    case 'expired':
      return 'gray';
  }
}

function toApiFilters(form: AuditFormState, page: number): AuditFilters {
  const filters: AuditFilters = { page, page_size: form.page_size };
  if (form.action) filters.action = form.action;
  if (form.actor_id.trim()) filters.actor_id = form.actor_id.trim();
  if (form.resource_type) filters.resource_type = form.resource_type;
  if (form.resource_id.trim()) filters.resource_id = form.resource_id.trim();
  if (form.decision) filters.decision = form.decision;
  const from = toIsoFromLocalInput(form.from);
  const to = toIsoFromLocalInput(form.to);
  if (from) filters.from = from;
  if (to) filters.to = to;
  return filters;
}

function renderResource(event: AuditEvent) {
  const r = event.resource;
  const parts: string[] = [];
  if (r.group_name) parts.push(`组名：${r.group_name}`);
  if (r.id) parts.push(`ID：${r.id}`);
  if (r.project_id) parts.push(`项目：${r.project_id}`);
  if (r.connector_id) parts.push(`连接器：${r.connector_id}`);
  if (r.path) parts.push(`路径：${r.path}`);
  return (
    <div className="audit-resource">
      <div>
        <Badge tone="gray">{resourceTypeLabel(r.type)}</Badge> <code className="mono small">{r.type}</code>
      </div>
      {parts.map((p) => (
        <div key={p} className="mono small audit-resource-part">
          {p}
        </div>
      ))}
    </div>
  );
}

export function AuditPage() {
  const { api, user, isAdmin } = useAuth();
  const [form, setForm] = useState<AuditFormState>({ ...EMPTY_FORM });
  const [applied, setApplied] = useState<AuditFormState>({ ...EMPTY_FORM });
  const [page, setPage] = useState(1);
  const [data, setData] = useState<AuditPageData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  const fetchAudit = useCallback(
    async (f: AuditFormState, targetPage: number) => {
      setLoading(true);
      setError(null);
      try {
        const result = await api.queryAudit(toApiFilters(f, targetPage));
        setData(result);
      } catch (err) {
        setError(describeError(err));
        setData(null);
      } finally {
        setLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    void fetchAudit(applied, page);
  }, [fetchAudit, applied, page, reloadKey]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setApplied({ ...form });
    setPage(1);
    setReloadKey((k) => k + 1);
  };

  const reset = () => {
    setForm({ ...EMPTY_FORM });
    setApplied({ ...EMPTY_FORM });
    setPage(1);
    setReloadKey((k) => k + 1);
  };

  const hasFilters =
    !!applied.action ||
    !!applied.actor_id.trim() ||
    !!applied.resource_type ||
    !!applied.resource_id.trim() ||
    !!applied.decision ||
    !!applied.from ||
    !!applied.to;

  return (
    <div className="page" data-testid="audit-page">
      <PageHeader
        title="审计"
        description={
          isAdmin
            ? '管理员可查询全部审计事件。审计只读，无更新/删除接口；事件不包含原文、凭据、ticket 明文或未脱敏个人信息。'
            : '审计查询范围由服务端控制：普通用户仅可见自己的操作记录及相关资源记录（资源所有者/审批人/管理权范围）。审计只读。'
        }
        actions={
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => setReloadKey((k) => k + 1)} data-testid="audit-refresh">
            刷新
          </button>
        }
      />

      <form className="card filter-card" onSubmit={submit} data-testid="audit-filter-form">
        <div className="filter-grid filter-grid-4">
          <label className="filter-field">
            <span>动作（action）</span>
            <select
              className="input"
              value={form.action}
              onChange={(e) => setForm({ ...form, action: e.target.value })}
              data-testid="audit-action"
            >
              <option value="">全部动作</option>
              {AUDIT_ACTIONS.map((a) => (
                <option key={a} value={a}>
                  {auditActionLabel(a)}（{a}）
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>操作者 ID（actor_id）</span>
            <input
              className="input"
              type="text"
              placeholder="用户/连接器/系统 ID"
              value={form.actor_id}
              onChange={(e) => setForm({ ...form, actor_id: e.target.value })}
              data-testid="audit-actor-id"
            />
          </label>
          <label className="filter-field">
            <span>资源类型（resource_type）</span>
            <select
              className="input"
              value={form.resource_type}
              onChange={(e) => setForm({ ...form, resource_type: e.target.value })}
              data-testid="audit-resource-type"
            >
              <option value="">全部资源类型</option>
              {RESOURCE_TYPES.map((r) => (
                <option key={r} value={r}>
                  {resourceTypeLabel(r)}（{r}）
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>资源 ID（resource_id）</span>
            <input
              className="input"
              type="text"
              placeholder="资源 UUID / 标识"
              value={form.resource_id}
              onChange={(e) => setForm({ ...form, resource_id: e.target.value })}
              data-testid="audit-resource-id"
            />
          </label>
          <label className="filter-field">
            <span>决策（decision）</span>
            <select
              className="input"
              value={form.decision}
              onChange={(e) => setForm({ ...form, decision: e.target.value as '' | AuditDecision })}
              data-testid="audit-decision"
            >
              <option value="">全部决策</option>
              {DECISIONS.map((d) => (
                <option key={d} value={d}>
                  {decisionLabel(d)}（{d}）
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>时间从（from）</span>
            <input
              className="input"
              type="datetime-local"
              value={form.from}
              onChange={(e) => setForm({ ...form, from: e.target.value })}
              data-testid="audit-from"
            />
          </label>
          <label className="filter-field">
            <span>时间到（to）</span>
            <input
              className="input"
              type="datetime-local"
              value={form.to}
              onChange={(e) => setForm({ ...form, to: e.target.value })}
              data-testid="audit-to"
            />
          </label>
          <label className="filter-field">
            <span>每页条数</span>
            <select
              className="input"
              value={form.page_size}
              onChange={(e) => setForm({ ...form, page_size: Number(e.target.value) })}
              data-testid="audit-page-size"
            >
              {PAGE_SIZE_OPTIONS.map((n) => (
                <option key={n} value={n}>
                  {n} 条 / 页
                </option>
              ))}
            </select>
          </label>
        </div>
        <div className="filter-actions">
          <button type="submit" className="btn btn-primary btn-sm" data-testid="audit-submit">
            查询
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={reset} data-testid="audit-reset">
            重置
          </button>
          <span className="muted small">过滤条件按 AND 组合；按发生时间倒序（occurred_at, event_id）；范围为服务端过滤后的总数。</span>
        </div>
      </form>

      <div className="result-head">
        <div>
          {user ? (
            <span>
              当前账号：{user.display_name}（{user.username}）{isAdmin ? ' · 管理员（全部范围）' : ' · 普通范围（服务端控制）'}
            </span>
          ) : null}
        </div>
        {data && !loading ? (
          <div className="result-count" data-testid="audit-total">
            共 {data.total} 条事件
          </div>
        ) : null}
      </div>

      {loading ? <Loading label="正在查询审计事件…" /> : null}
      {error && !loading ? (
        <ErrorState
          title="查询审计失败"
          message={error}
          onRetry={() => void fetchAudit(applied, page)}
          testId="audit-error"
        />
      ) : null}

      {!loading && !error && data && data.items.length === 0 ? (
        <EmptyState
          testId="audit-empty"
          title={hasFilters ? '没有符合条件的审计记录' : '暂无审计记录'}
          description={
            hasFilters
              ? '当前过滤条件下没有可见记录。可调整动作、时间范围或清除过滤条件后重试；查询范围由服务端按你的权限决定。'
              : '在你的可见范围内还没有审计事件。执行登录、检索、查看、申请/审批、取数等操作后会生成审计记录。'
          }
          action={
            hasFilters ? (
              <button type="button" className="btn btn-secondary" onClick={reset} data-testid="audit-empty-reset">
                清除过滤条件
              </button>
            ) : undefined
          }
        />
      ) : null}

      {!loading && !error && data && data.items.length > 0 ? (
        <>
          <div className="card table-card">
            <div className="table-wrap">
              <table className="data-table audit-table" data-testid="audit-table">
                <thead>
                  <tr>
                    <th>发生时间</th>
                    <th>动作</th>
                    <th>操作者</th>
                    <th>来源网络</th>
                    <th>资源</th>
                    <th>决策</th>
                    <th>原因</th>
                    <th>请求 ID</th>
                    <th>事件 ID</th>
                  </tr>
                </thead>
                <tbody>
                  {data.items.map((event) => (
                    <tr key={event.event_id} data-testid="audit-row" data-action={event.action} data-decision={event.decision}>
                      <td title={event.occurred_at} className="cell-nowrap" data-testid="audit-occurred-at">
                        {formatDateTimeSeconds(event.occurred_at)}
                      </td>
                      <td>
                        <div className="cell-strong">{auditActionLabel(event.action)}</div>
                        <code className="mono small muted">{event.action}</code>
                      </td>
                      <td>
                        <div>
                          <Badge tone="gray">{actorTypeLabel(event.actor.type)}</Badge>
                        </div>
                        {event.actor.username ? (
                          <div className="cell-strong audit-actor-name" data-testid="audit-actor-username" title="操作者用户名">
                            {event.actor.username}
                          </div>
                        ) : null}
                        <code className="mono small audit-id" data-testid="audit-actor-id-cell">
                          {event.actor.id}
                        </code>
                      </td>
                      <td>
                        {event.network?.ip ? (
                          <code
                            className="mono small audit-network"
                            data-testid="audit-network-cell"
                            title="操作请求的 TCP 对端 IP/端口（不信任转发头）"
                          >
                            {formatNetwork(event.network)}
                          </code>
                        ) : (
                          <span className="muted" data-testid="audit-network-cell">
                            —
                          </span>
                        )}
                      </td>
                      <td>{renderResource(event)}</td>
                      <td>
                        <Badge tone={decisionTone(event.decision)} testId="audit-decision-badge">
                          {decisionLabel(event.decision)}
                        </Badge>
                        <div>
                          <code className="mono small muted">{event.decision}</code>
                        </div>
                      </td>
                      <td>
                        {event.reason ? <code className="mono small">{event.reason}</code> : <span className="muted">—</span>}
                      </td>
                      <td>
                        <code className="mono small audit-id">{event.request_id}</code>
                      </td>
                      <td>
                        <code className="mono small audit-id">{event.event_id}</code>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
          <Pagination
            testId="audit-pagination"
            page={data.page}
            pageSize={data.page_size}
            total={data.total}
            onChange={(p) => setPage(p)}
          />
        </>
      ) : null}

      <div className="muted small">
        审计事件字段：event_id、occurred_at、actor（type / id / username）、action、network（ip / port）、resource（type / id / group_name / connector_id / project_id / path）、decision、reason、request_id。
        操作者用户名与组名由服务端在查询时按当前用户/组记录补充（只对可见事件补充，不存名称快照）；未找到对应记录时仅展示 ID。
        来源网络为请求的 TCP 对端 IP/端口（不信任 X-Forwarded-For/Forwarded 等转发头）；后台/系统事件无来源网络时显示 —。
        取数审计以 ticket 签发（ticket.issue）与核销（ticket.redeem）为准，不记录下载完成结果；审计查询本身不产生审计。
      </div>
    </div>
  );
}
