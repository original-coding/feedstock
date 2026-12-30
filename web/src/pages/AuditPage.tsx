// 审计查询：主筛选使用业务条件与操作者用户名；原始 actor/resource/event/request ID 与协议字段
// 收进可折叠“高级筛选”和行内“技术详情”，主列展示名称/路径/用户名；查询范围由服务端控制。
import { Fragment, useCallback, useEffect, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import {
  Badge,
  EmptyState,
  ErrorState,
  Loading,
  PageHeader,
  Pagination,
  TechField,
  type BadgeTone,
} from '../components/ui';
import {
  AUDIT_ACTIONS,
  RESOURCE_TYPES,
  auditActionLabel,
  auditActorDisplay,
  auditResourceDisplay,
  decisionLabel,
  formatDateTimeSeconds,
  formatNetwork,
  resourceTypeLabel,
} from '../lib/format';
import { describeError } from '../lib/problem';
import { toIsoFromLocalInput } from '../lib/validation';
import type { AuditDecision, AuditFilters, AuditPage as AuditPageData } from '../types';

interface AuditFormState {
  action: string;
  actor_username: string;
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
  actor_username: '',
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
  if (form.actor_username.trim()) filters.actor_username = form.actor_username.trim();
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

export function AuditPage() {
  const { api, user, isAdmin } = useAuth();
  const [form, setForm] = useState<AuditFormState>({ ...EMPTY_FORM });
  const [applied, setApplied] = useState<AuditFormState>({ ...EMPTY_FORM });
  const [page, setPage] = useState(1);
  const [data, setData] = useState<AuditPageData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());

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

  useEffect(() => {
    if (applied.actor_id || applied.resource_type || applied.resource_id) setAdvancedOpen(true);
  }, [applied.actor_id, applied.resource_type, applied.resource_id]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setApplied({ ...form });
    setPage(1);
    setExpanded(new Set());
    setReloadKey((k) => k + 1);
  };

  const reset = () => {
    setForm({ ...EMPTY_FORM });
    setApplied({ ...EMPTY_FORM });
    setPage(1);
    setExpanded(new Set());
    setAdvancedOpen(false);
    setReloadKey((k) => k + 1);
  };

  const clearAdvanced = () => {
    setForm((f) => ({ ...f, actor_id: '', resource_type: '', resource_id: '' }));
    setApplied((f) => ({ ...f, actor_id: '', resource_type: '', resource_id: '' }));
    setPage(1);
    setExpanded(new Set());
    setAdvancedOpen(false);
    setReloadKey((k) => k + 1);
  };

  const toggleTech = (eventId: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(eventId)) next.delete(eventId);
      else next.add(eventId);
      return next;
    });
  };

  const hasFilters =
    !!applied.action ||
    !!applied.actor_username.trim() ||
    !!applied.actor_id.trim() ||
    !!applied.resource_type ||
    !!applied.resource_id.trim() ||
    !!applied.decision ||
    !!applied.from ||
    !!applied.to;

  const appliedHasAdvanced = !!applied.actor_id || !!applied.resource_type || !!applied.resource_id;

  return (
    <div className="page" data-testid="audit-page">
      <PageHeader
        title="审计"
        description={
          isAdmin
            ? '管理员可查询全部审计事件。审计只读，无更新/删除接口；事件不包含原文、凭据、取数凭证明文或未脱敏个人信息。'
            : '审计查询范围由服务端控制：普通用户仅可见自己的操作记录及相关资源记录（资源所有者/审批人/管理权范围）。审计只读。'
        }
        actions={
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => setReloadKey((k) => k + 1)} data-testid="audit-refresh">
            刷新
          </button>
        }
      />

      <form className="card filter-card" onSubmit={submit} data-testid="audit-filter-form">
        <div className="filter-grid filter-grid-3">
          <label className="filter-field">
            <span>动作</span>
            <select
              className="input"
              value={form.action}
              onChange={(e) => setForm({ ...form, action: e.target.value })}
              data-testid="audit-action"
            >
              <option value="">全部动作</option>
              {AUDIT_ACTIONS.map((a) => (
                <option key={a} value={a} title={a}>
                  {auditActionLabel(a)}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>操作者用户名</span>
            <input
              className="input"
              type="text"
              placeholder="用户登录名（精确匹配），例如 alice"
              value={form.actor_username}
              onChange={(e) => setForm({ ...form, actor_username: e.target.value })}
              data-testid="audit-filter-actor-username"
            />
          </label>
          <label className="filter-field">
            <span>决策</span>
            <select
              className="input"
              value={form.decision}
              onChange={(e) => setForm({ ...form, decision: e.target.value as '' | AuditDecision })}
              data-testid="audit-decision"
            >
              <option value="">全部决策</option>
              {DECISIONS.map((d) => (
                <option key={d} value={d} title={d}>
                  {decisionLabel(d)}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>时间从</span>
            <input
              className="input"
              type="datetime-local"
              value={form.from}
              onChange={(e) => setForm({ ...form, from: e.target.value })}
              data-testid="audit-from"
            />
          </label>
          <label className="filter-field">
            <span>时间到</span>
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

        <div className="filter-advanced-bar">
          <button
            type="button"
            className="advanced-toggle"
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((v) => !v)}
            data-testid="audit-advanced-toggle"
          >
            {advancedOpen ? '收起高级筛选（按 ID/协议字段）' : '高级筛选（按 ID/协议字段）'}
          </button>
          {appliedHasAdvanced ? (
            <span className="advanced-active-note" data-testid="audit-advanced-note">
              正在按高级 ID/协议字段筛选。
              <button type="button" className="link-btn" onClick={clearAdvanced} data-testid="audit-clear-advanced">
                清除高级条件
              </button>
            </span>
          ) : null}
          <span className="muted small">主流程用动作、决策与操作者用户名；原始 ID 与协议字段仅在高级筛选/排障时使用。</span>
        </div>

        {advancedOpen ? (
          <div className="advanced-filters" data-testid="audit-advanced-filters">
            <div className="filter-grid filter-grid-3">
              <label className="filter-field">
                <span>操作者 ID（actor_id，高级）</span>
                <input
                  className="input"
                  type="text"
                  placeholder="用户/连接器/系统 UUID"
                  value={form.actor_id}
                  onChange={(e) => setForm({ ...form, actor_id: e.target.value })}
                  data-testid="audit-actor-id"
                />
              </label>
              <label className="filter-field">
                <span>资源类型（resource_type，高级）</span>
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
                <span>资源 ID（resource_id，高级）</span>
                <input
                  className="input"
                  type="text"
                  placeholder="资源 UUID / 标识"
                  value={form.resource_id}
                  onChange={(e) => setForm({ ...form, resource_id: e.target.value })}
                  data-testid="audit-resource-id"
                />
              </label>
            </div>
            <div className="field-hint">
              已删除/不可见资源仍可按 ID 追溯；事件本身仍受服务端可见范围限制。主列名称由服务端按当前可见记录解析。
            </div>
          </div>
        ) : null}

        <div className="filter-actions">
          <button type="submit" className="btn btn-primary btn-sm" data-testid="audit-submit">
            查询
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={reset} data-testid="audit-reset">
            重置
          </button>
          <span className="muted small">过滤条件同时生效；按发生时间倒序；范围为服务端过滤后的总数。</span>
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
                    <th>技术详情</th>
                  </tr>
                </thead>
                <tbody>
                  {data.items.map((event) => {
                    const actor = auditActorDisplay(event.actor);
                    const resource = auditResourceDisplay(event.resource);
                    const isOpen = expanded.has(event.event_id);
                    return (
                      <Fragment key={event.event_id}>
                        <tr
                          data-testid="audit-row"
                          data-event-id={event.event_id}
                          data-action={event.action}
                          data-decision={event.decision}
                        >
                          <td title={event.occurred_at} className="cell-nowrap" data-testid="audit-occurred-at">
                            {formatDateTimeSeconds(event.occurred_at)}
                          </td>
                          <td>
                            <div className="cell-strong">{auditActionLabel(event.action)}</div>
                          </td>
                          <td>
                            <div>
                              <Badge tone="gray">{actor.kindLabel}</Badge>
                            </div>
                            <div
                              className={`cell-strong audit-actor-name${actor.unresolved ? ' is-unresolved' : ''}`}
                              data-testid={actor.username && actor.name === actor.username ? 'audit-actor-username' : 'audit-actor-name'}
                            >
                              {actor.name}
                            </div>
                            {actor.username && actor.name !== actor.username ? (
                              <div className="muted small">
                                @<span data-testid="audit-actor-username">{actor.username}</span>
                              </div>
                            ) : null}
                          </td>
                          <td>
                            {event.network?.ip ? (
                              <code
                                className="mono small audit-network"
                                data-testid="audit-network-cell"
                                title="操作请求的 TCP 对端 IP（不信任转发头）"
                              >
                                {formatNetwork(event.network)}
                              </code>
                            ) : (
                              <span className="muted" data-testid="audit-network-cell">
                                —
                              </span>
                            )}
                          </td>
                          <td>
                            <div className="audit-resource">
                              <div>
                                <Badge tone="gray">{resource.typeLabel}</Badge>
                              </div>
                              <div
                                className={`audit-resource-name${resource.unresolved ? ' is-unresolved' : ''}`}
                                data-testid="audit-resource-label"
                              >
                                {resource.label}
                              </div>
                            </div>
                          </td>
                          <td>
                            <Badge tone={decisionTone(event.decision)} testId="audit-decision-badge">
                              {decisionLabel(event.decision)}
                            </Badge>
                          </td>
                          <td>
                            {event.reason ? <code className="mono small">{event.reason}</code> : <span className="muted">—</span>}
                          </td>
                          <td>
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              aria-expanded={isOpen}
                              onClick={() => toggleTech(event.event_id)}
                              data-testid="audit-tech-toggle"
                            >
                              {isOpen ? '收起' : '展开'}
                            </button>
                          </td>
                        </tr>
                        {isOpen ? (
                          <tr className="audit-tech-row" data-testid="audit-tech-row" data-event-id={event.event_id}>
                            <td colSpan={8}>
                              <div className="tech-grid">
                                <TechField label="事件 ID" value={event.event_id} copyValue={event.event_id} testId="audit-tech-event-id" />
                                <TechField label="请求 ID" value={event.request_id} copyValue={event.request_id} testId="audit-tech-request-id" />
                                <TechField label="发生时间（occurred_at）" value={event.occurred_at} />
                                <TechField label="动作（action）" value={event.action} />
                                <TechField label="决策（decision）" value={event.decision} />
                                <TechField label="操作者类型（actor.type）" value={event.actor.type} />
                                <TechField
                                  label="操作者 ID（actor.id）"
                                  value={event.actor.id}
                                  copyValue={event.actor.id}
                                  testId="audit-actor-id-cell"
                                />
                                {event.actor.username ? (
                                  <TechField label="操作者用户名（actor.username）" value={event.actor.username} />
                                ) : null}
                                {event.actor.display_name ? (
                                  <TechField label="操作者显示名（actor.display_name）" value={event.actor.display_name} />
                                ) : null}
                                {event.actor.connector_name ? (
                                  <TechField label="连接器名（actor.connector_name）" value={event.actor.connector_name} />
                                ) : null}
                                <TechField label="资源类型（resource.type）" value={event.resource.type} />
                                {event.resource.id ? (
                                  <TechField
                                    label="资源 ID（resource.id）"
                                    value={event.resource.id}
                                    copyValue={event.resource.id}
                                    testId="audit-tech-resource-id"
                                  />
                                ) : null}
                                {event.resource.project_id ? (
                                  <TechField
                                    label="项目 ID（resource.project_id）"
                                    value={event.resource.project_id}
                                    copyValue={event.resource.project_id}
                                  />
                                ) : null}
                                {event.resource.connector_id ? (
                                  <TechField
                                    label="连接器 ID（resource.connector_id）"
                                    value={event.resource.connector_id}
                                    copyValue={event.resource.connector_id}
                                  />
                                ) : null}
                                {event.resource.group_name ? (
                                  <TechField label="组名（resource.group_name）" value={event.resource.group_name} />
                                ) : null}
                                {event.resource.display_name ? (
                                  <TechField label="资源显示名（resource.display_name）" value={event.resource.display_name} />
                                ) : null}
                                {event.resource.project_name ? (
                                  <TechField label="项目名（resource.project_name）" value={event.resource.project_name} />
                                ) : null}
                                {event.resource.connector_name ? (
                                  <TechField label="连接器名（resource.connector_name）" value={event.resource.connector_name} />
                                ) : null}
                                {event.resource.path ? (
                                  <TechField label="路径（resource.path）" value={event.resource.path} />
                                ) : null}
                                {event.network?.ip ? (
                                  <TechField label="来源网络（network.ip）" value={event.network.ip} />
                                ) : null}
                                {event.reason ? <TechField label="原因（reason）" value={event.reason} /> : null}
                              </div>
                            </td>
                          </tr>
                        ) : null}
                      </Fragment>
                    );
                  })}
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
        审计事件字段：event_id、occurred_at、actor（type / id / username / display_name / connector_name）、action、network（ip）、
        resource（type / id / display_name / project_name / connector_name / group_name / connector_id / project_id / path）、decision、reason、request_id。
        名称由服务端在查询时按当前可见记录解析（只对可见事件补充，不存名称快照）；未解析时显示“未解析/当前不可见”，
        原始 ID、事件 ID、请求 ID 与协议字段可在行内“技术详情”查看和复制。
        来源网络为请求的 TCP 对端 IP（不记录端口，不信任 X-Forwarded-For/Forwarded 等转发头）；后台/系统事件无来源网络时显示 —。
        取数审计以取数凭证的签发与核销为准，不记录下载完成结果；审计查询本身不产生审计。
      </div>
    </div>
  );
}
