import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { ApplyAccessDialog, type ApplyTarget } from '../components/GrantDialogs';
import { FileAccessActions } from '../components/FileAccessActions';
import { ProjectDetailModal } from '../components/ProjectDetailModal';
import {
  Badge,
  EmptyState,
  ErrorState,
  Loading,
  PageHeader,
  Pagination,
} from '../components/ui';
import {
  accessStatusLabel,
  accessSummaryLabel,
  classificationTitle,
  connectorLabel,
  formatDateTime,
  matchedByLabel,
} from '../lib/format';
import { describeError } from '../lib/problem';
import { parseTags, toIsoFromLocalInput, isoToLocalInput } from '../lib/validation';
import { effectiveAccessStatus } from '../lib/format';
import { Link, useRouter } from '../router/router';
import type {
  AccessStatus,
  Classification,
  Connector,
  MatchedFile,
  ProjectCard,
  SearchFilters,
  SearchMode,
  SearchPage,
  UserRef,
} from '../types';

interface DiscoverState {
  q: string;
  search_mode: SearchMode;
  connector_id: string;
  tagInput: string;
  classification: '' | Classification;
  project_name: string;
  path: string;
  updated_from: string;
  updated_to: string;
  access_status: '' | AccessStatus;
  page: number;
  page_size: number;
}

const PAGE_SIZE_OPTIONS = [5, 10, 20];
const DEFAULT_PAGE_SIZE = 10;
const SEARCH_MODES: SearchMode[] = ['hybrid', 'keyword', 'semantic'];
const ACCESS_STATUSES: AccessStatus[] = ['owner', 'direct', 'granted', 'pending', 'requestable'];

function parseDiscoverSearch(search: string): DiscoverState {
  const p = new URLSearchParams(search);
  const mode = p.get('search_mode');
  const cls = p.get('classification');
  const access = p.get('access_status');
  const page = Number(p.get('page') ?? '1');
  const size = Number(p.get('page_size') ?? String(DEFAULT_PAGE_SIZE));
  return {
    q: p.get('q') ?? '',
    search_mode: SEARCH_MODES.includes(mode as SearchMode) ? (mode as SearchMode) : 'hybrid',
    connector_id: p.get('connector_id') ?? '',
    tagInput: p.getAll('tag').join(', '),
    classification: cls === 'L1' || cls === 'L2' ? cls : '',
    project_name: p.get('project_name') ?? '',
    path: p.get('path') ?? '',
    updated_from: isoToLocalInput(p.get('updated_from')),
    updated_to: isoToLocalInput(p.get('updated_to')),
    access_status: ACCESS_STATUSES.includes(access as AccessStatus) ? (access as AccessStatus) : '',
    page: Number.isFinite(page) && page >= 1 ? Math.floor(page) : 1,
    page_size: Number.isFinite(size) && size >= 1 && size <= 200 ? Math.floor(size) : DEFAULT_PAGE_SIZE,
  };
}

function buildDiscoverParams(state: DiscoverState, pageOverride?: number): URLSearchParams {
  const params = new URLSearchParams();
  const q = state.q.trim();
  if (q) {
    params.set('q', q);
    if (state.search_mode !== 'hybrid') params.set('search_mode', state.search_mode);
  }
  if (state.connector_id) params.set('connector_id', state.connector_id);
  for (const tag of parseTags(state.tagInput)) params.append('tag', tag);
  if (state.classification) params.set('classification', state.classification);
  if (state.project_name.trim()) params.set('project_name', state.project_name.trim());
  if (state.path.trim()) params.set('path', state.path.trim());
  const from = toIsoFromLocalInput(state.updated_from);
  const to = toIsoFromLocalInput(state.updated_to);
  if (from) params.set('updated_from', from);
  if (to) params.set('updated_to', to);
  if (state.access_status) params.set('access_status', state.access_status);
  const page = pageOverride ?? state.page;
  if (page > 1) params.set('page', String(page));
  if (state.page_size !== DEFAULT_PAGE_SIZE) params.set('page_size', String(state.page_size));
  return params;
}

function toSearchFilters(state: DiscoverState): SearchFilters {
  const q = state.q.trim();
  const filters: SearchFilters = {
    page: state.page,
    page_size: state.page_size,
  };
  if (q) {
    filters.q = q;
    filters.search_mode = state.search_mode;
  }
  if (state.connector_id) filters.connector_id = state.connector_id;
  const tags = parseTags(state.tagInput);
  if (tags.length > 0) filters.tag = tags;
  if (state.classification) filters.classification = state.classification;
  if (state.project_name.trim()) filters.project_name = state.project_name.trim();
  if (state.path.trim()) filters.path = state.path.trim();
  const from = toIsoFromLocalInput(state.updated_from);
  const to = toIsoFromLocalInput(state.updated_to);
  if (from) filters.updated_from = from;
  if (to) filters.updated_to = to;
  if (state.access_status) filters.access_status = state.access_status;
  return filters;
}

const emptyDraft: DiscoverState = {
  q: '',
  search_mode: 'hybrid',
  connector_id: '',
  tagInput: '',
  classification: '',
  project_name: '',
  path: '',
  updated_from: '',
  updated_to: '',
  access_status: '',
  page: 1,
  page_size: DEFAULT_PAGE_SIZE,
};

function summaryTone(summary: ProjectCard['access_summary']): 'green' | 'amber' | 'gray' {
  if (summary === 'direct') return 'green';
  if (summary === 'partial') return 'amber';
  return 'gray';
}

function accessTone(status: AccessStatus): 'green' | 'blue' | 'amber' | 'gray' {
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

export function DiscoverPage() {
  const { api, user } = useAuth();
  const { search, navigate } = useRouter();

  const [draft, setDraft] = useState<DiscoverState>(() => parseDiscoverSearch(search));
  const [applied, setApplied] = useState<DiscoverState>(() => parseDiscoverSearch(search));
  const [result, setResult] = useState<SearchPage | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [connectors, setConnectors] = useState<Connector[]>([]);
  // 记录检索结果中出现过的连接器（名称/所有者来自结果卡片），便于普通用户按“他人连接器”过滤
  // （/connectors/list 只返回自己的连接器；不要求普通用户枚举全部连接器）。
  const [knownConnectors, setKnownConnectors] = useState<Record<string, { name?: string; owner?: UserRef }>>({});
  const [detailProjectId, setDetailProjectId] = useState<string | null>(null);
  const [applyTarget, setApplyTarget] = useState<ApplyTarget | null>(null);
  const requestSeq = useRef(0);

  const runSearch = useCallback(
    async (state: DiscoverState) => {
      const seq = ++requestSeq.current;
      setLoading(true);
      setError(null);
      try {
        const page = await api.search(toSearchFilters(state));
        if (seq !== requestSeq.current) return;
        setResult(page);
        if (page.items.length > 0) {
          setKnownConnectors((prev) => {
            let changed = false;
            const next = { ...prev };
            for (const item of page.items) {
              if (!item.connector_name && !item.connector_owner) continue;
              const cur = next[item.connector_id];
              if (
                cur?.name === item.connector_name &&
                cur?.owner?.user_id === item.connector_owner?.user_id &&
                cur?.owner?.display_name === item.connector_owner?.display_name
              ) {
                continue;
              }
              next[item.connector_id] = {
                name: item.connector_name ?? cur?.name,
                owner: item.connector_owner ?? cur?.owner,
              };
              changed = true;
            }
            return changed ? next : prev;
          });
        }
      } catch (err) {
        if (seq !== requestSeq.current) return;
        setError(describeError(err));
        setResult(null);
      } finally {
        if (seq === requestSeq.current) setLoading(false);
      }
    },
    [api],
  );

  useEffect(() => {
    void api
      .listConnectors()
      .then((list) => setConnectors(list))
      .catch(() => undefined);
  }, [api]);

  useEffect(() => {
    const next = parseDiscoverSearch(search);
    setDraft(next);
    setApplied(next);
    void runSearch(next);
  }, [search, runSearch]);

  const submitSearch = (event: FormEvent) => {
    event.preventDefault();
    const params = buildDiscoverParams({ ...draft, page: 1 });
    const target = params.toString() ? `/discover?${params.toString()}` : '/discover';
    if (target === `/discover${search}`) {
      void runSearch({ ...draft, page: 1 });
    } else {
      navigate(target);
    }
  };

  const resetFilters = () => {
    setDraft({ ...emptyDraft });
    navigate('/discover');
  };

  const goToPage = (page: number) => {
    const params = buildDiscoverParams(applied, page);
    const target = params.toString() ? `/discover?${params.toString()}` : '/discover';
    navigate(target);
  };

  const connectorMap = useMemo(() => {
    const map = new Map<string, Connector>();
    for (const c of connectors) map.set(c.connector_id, c);
    return map;
  }, [connectors]);

  const connectorOptions = useMemo(() => {
    const ids = new Set<string>();
    for (const c of connectors) ids.add(c.connector_id);
    for (const id of Object.keys(knownConnectors)) ids.add(id);
    if (applied.connector_id) ids.add(applied.connector_id);
    for (const item of result?.items ?? []) ids.add(item.connector_id);
    return [...ids]
      .map((id) => {
        const own = connectorMap.get(id);
        const known = knownConnectors[id];
        const name = own?.name ?? known?.name;
        const owner = own?.owner ?? known?.owner;
        let label: string;
        if (name || owner) label = connectorLabel(name, owner);
        else if (applied.connector_id === id) label = '未命名连接器（当前筛选）';
        else label = '未命名连接器';
        return { id, label };
      })
      .sort((a, b) => a.label.localeCompare(b.label, 'zh-CN') || a.id.localeCompare(b.id));
  }, [connectors, connectorMap, knownConnectors, result, applied.connector_id]);

  const hasActiveFilter =
    !!applied.q.trim() ||
    applied.search_mode !== 'hybrid' ||
    !!applied.connector_id ||
    !!applied.tagInput.trim() ||
    !!applied.classification ||
    !!applied.project_name.trim() ||
    !!applied.path.trim() ||
    !!applied.updated_from ||
    !!applied.updated_to ||
    !!applied.access_status;

  const handleApplyFromCard = (project: ProjectCard) => {
    const requestable = project.matched_files.filter(
      (f) => effectiveAccessStatus(f, user?.user_id, project.owner.user_id) === 'requestable' && f.classification === 'L2',
    );
    if (requestable.length === 1) {
      const f = requestable[0];
      setApplyTarget({
        resources: [{ type: 'file', id: f.file_id }],
        label: `${project.project_name} / ${f.path}`,
        classifications: [f.classification],
        ownerId: project.owner.user_id,
      });
    } else {
      setDetailProjectId(project.project_id);
    }
  };

  const pageSizeOptions = PAGE_SIZE_OPTIONS.includes(applied.page_size)
    ? PAGE_SIZE_OPTIONS
    : [...PAGE_SIZE_OPTIONS, applied.page_size].sort((a, b) => a - b);

  return (
    <div className="page" data-testid="discover-page">
      <PageHeader
        title="发现数据"
        description="按关键词、语义或混合模式检索可见项目；多个过滤条件同时生效。隐藏资源与不可见文件不会出现在结果中。"
      />

      <form className="card search-card" onSubmit={submitSearch} data-testid="discover-search-form">
        <div className="search-bar">
          <input
            className="input search-input"
            type="search"
            placeholder="搜索项目摘要与文件摘要，例如：收入 回款 周会…"
            value={draft.q}
            onChange={(e) => setDraft({ ...draft, q: e.target.value })}
            maxLength={2048}
            aria-label="搜索关键词"
            data-testid="search-q"
          />
          <select
            className="input mode-select"
            value={draft.search_mode}
            onChange={(e) => setDraft({ ...draft, search_mode: e.target.value as SearchMode })}
            aria-label="检索模式"
            data-testid="search-mode"
          >
            <option value="hybrid">混合（关键词 + 语义）</option>
            <option value="keyword">关键词</option>
            <option value="semantic">语义</option>
          </select>
          <button type="submit" className="btn btn-primary" data-testid="search-submit">
            搜索
          </button>
          <button type="button" className="btn btn-secondary" onClick={resetFilters} data-testid="search-reset">
            重置
          </button>
        </div>
        <div className="filter-grid">
          <label className="filter-field">
            <span>连接器</span>
            <select
              className="input"
              value={draft.connector_id}
              onChange={(e) => setDraft({ ...draft, connector_id: e.target.value })}
              data-testid="filter-connector"
            >
              <option value="">全部连接器</option>
              {connectorOptions.map((opt) => (
                <option key={opt.id} value={opt.id}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>业务标签（全部命中，逗号分隔）</span>
            <input
              className="input"
              type="text"
              placeholder="例如：运营, 周会"
              value={draft.tagInput}
              onChange={(e) => setDraft({ ...draft, tagInput: e.target.value })}
              data-testid="filter-tag"
            />
          </label>
          <label className="filter-field">
            <span>密级</span>
            <select
              className="input"
              value={draft.classification}
              onChange={(e) => setDraft({ ...draft, classification: e.target.value as '' | Classification })}
              data-testid="filter-classification"
            >
              <option value="">全部密级</option>
              <option value="L1">L1</option>
              <option value="L2">L2</option>
            </select>
          </label>
          <label className="filter-field">
            <span>访问状态（至少一个文件）</span>
            <select
              className="input"
              value={draft.access_status}
              onChange={(e) => setDraft({ ...draft, access_status: e.target.value as '' | AccessStatus })}
              data-testid="filter-access-status"
            >
              <option value="">全部状态</option>
              {ACCESS_STATUSES.map((s) => (
                <option key={s} value={s}>
                  {accessStatusLabel(s)}
                </option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>项目名（精确）</span>
            <input
              className="input"
              type="text"
              placeholder="例如：运营周会"
              value={draft.project_name}
              onChange={(e) => setDraft({ ...draft, project_name: e.target.value })}
              maxLength={200}
              data-testid="filter-project-name"
            />
          </label>
          <label className="filter-field">
            <span>文件路径包含（区分大小写）</span>
            <input
              className="input"
              type="text"
              placeholder="例如：收入/"
              value={draft.path}
              onChange={(e) => setDraft({ ...draft, path: e.target.value })}
              maxLength={4096}
              data-testid="filter-path"
            />
          </label>
          <label className="filter-field">
            <span>更新时间从</span>
            <input
              className="input"
              type="datetime-local"
              value={draft.updated_from}
              onChange={(e) => setDraft({ ...draft, updated_from: e.target.value })}
              data-testid="filter-updated-from"
            />
          </label>
          <label className="filter-field">
            <span>更新时间到</span>
            <input
              className="input"
              type="datetime-local"
              value={draft.updated_to}
              onChange={(e) => setDraft({ ...draft, updated_to: e.target.value })}
              data-testid="filter-updated-to"
            />
          </label>
          <label className="filter-field">
            <span>每页条数</span>
            <select
              className="input"
              value={draft.page_size}
              onChange={(e) => setDraft({ ...draft, page_size: Number(e.target.value) })}
              data-testid="filter-page-size"
            >
              {pageSizeOptions.map((n) => (
                <option key={n} value={n}>
                  {n} 条 / 页
                </option>
              ))}
            </select>
          </label>
        </div>
        <div className="filter-help">
          过滤条件在可见性过滤之后同时生效；检索结果按项目分页。无关键词时按更新时间倒序展示可见项目。
        </div>
      </form>

      <div className="result-head">
        <div>
          {applied.q.trim() ? (
            <span data-testid="result-mode">
              关键词「{applied.q.trim()}」 · 模式：
              {applied.search_mode === 'hybrid' ? '混合' : applied.search_mode === 'keyword' ? '关键词' : '语义'}
            </span>
          ) : (
            <span>未输入关键词：按更新时间倒序展示可见项目</span>
          )}
        </div>
        {result && !loading ? (
          <div className="result-count" data-testid="result-count">
            共 {result.total} 个项目
          </div>
        ) : null}
      </div>

      {loading ? <Loading label="正在检索可见项目…" /> : null}
      {error && !loading ? (
        <ErrorState
          title="检索失败"
          message={error}
          onRetry={() => void runSearch(applied)}
          testId="discover-error"
        />
      ) : null}

      {!loading && !error && result && result.items.length === 0 ? (
        <EmptyState
          testId="discover-empty"
          title={hasActiveFilter ? '没有找到匹配的项目' : '暂无可发现的可见项目'}
          description={
            hasActiveFilter
              ? '当前关键词或过滤条件下没有可见项目。可尝试更换关键词/检索模式，或清除部分过滤条件。'
              : '当前没有你可见的项目，或数据尚未接入。接入数据后请刷新页面；隐藏项目不会出现。'
          }
          action={
            hasActiveFilter ? (
              <button type="button" className="btn btn-secondary" onClick={resetFilters} data-testid="empty-reset">
                清除全部条件
              </button>
            ) : (
              <button type="button" className="btn btn-secondary" onClick={() => void runSearch(applied)}>
                刷新
              </button>
            )
          }
        />
      ) : null}

      {!loading && !error && result && result.items.length > 0 ? (
        <>
          <div className="project-list" data-testid="project-list">
            {result.items.map((project) => {
              const isOwner = project.owner.user_id === user?.user_id;
              const displayMatched: MatchedFile[] = project.matched_files ?? [];
              return (
                <article
                  className={`card project-card ${project.connector_online ? '' : 'project-card-offline'}`}
                  key={project.project_id}
                  data-testid="project-card"
                  data-project-id={project.project_id}
                  data-project-name={project.project_name}
                >
                  <div className="project-card-head">
                    <div className="project-title-wrap">
                      <h2 className="project-title" data-testid="project-name">
                        {project.project_name}
                      </h2>
                      <div className="project-badges">
                        <Badge
                          tone={project.project_max_classification === 'L2' ? 'amber' : 'teal'}
                          title={classificationTitle(project.project_max_classification)}
                          testId="project-max-classification"
                        >
                          最高密级 {project.project_max_classification}
                        </Badge>
                        <Badge
                          tone={summaryTone(project.access_summary)}
                          title="按当前可见/命中文件汇总的访问状态"
                          testId="project-access-summary"
                        >
                          {accessSummaryLabel(project.access_summary)}
                        </Badge>
                        <Badge
                          tone={project.connector_online ? 'green' : 'red'}
                          title={project.connector_online ? '连接器在线' : '连接器离线：可查看与申请，暂不可下载/更新'}
                          testId="project-connector-status"
                        >
                          {project.connector_online ? '连接器在线' : '连接器离线'}
                        </Badge>
                      </div>
                    </div>
                    <div className="project-actions">
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => setDetailProjectId(project.project_id)}
                        data-testid="project-detail-btn"
                      >
                        查看详情
                      </button>
                      {project.access_summary !== 'direct' ? (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => handleApplyFromCard(project)}
                          data-testid="project-apply-btn"
                        >
                          申请访问
                        </button>
                      ) : null}
                      <Link
                        to={`/manage?project_id=${encodeURIComponent(project.project_id)}`}
                        className="btn btn-ghost btn-sm"
                        data-testid="project-manage-link"
                      >
                        跳转管理
                      </Link>
                    </div>
                  </div>

                  <p className="project-summary" data-testid="project-summary">
                    {project.project_summary}
                  </p>

                  <div className="project-meta" data-testid="project-meta">
                    <span className="meta-item" title={`连接器 ID：${project.connector_id}`}>
                      <span className="meta-label">连接器</span>
                      <span className="meta-value" data-testid="project-connector-label">
                        {(() => {
                          const own = connectorMap.get(project.connector_id);
                          return connectorLabel(project.connector_name ?? own?.name, project.connector_owner ?? own?.owner);
                        })()}
                      </span>
                    </span>
                    <span className="meta-item">
                      <span className="meta-label">所有者</span>
                      <span className="meta-value">
                        {project.owner.display_name}
                        {isOwner ? '（我）' : ''}
                      </span>
                    </span>
                    <span className="meta-item">
                      <span className="meta-label">更新时间</span>
                      <span className="meta-value">{formatDateTime(project.updated_at)}</span>
                    </span>
                  </div>

                  {project.tags.length > 0 ? (
                    <div className="tag-row" data-testid="project-tags">
                      {project.tags.map((tag, i) => (
                        <span className="tag" key={`${tag}-${i}`}>
                          #{tag}
                        </span>
                      ))}
                    </div>
                  ) : null}

                  {!project.connector_online ? (
                    <div className="offline-note" data-testid="project-offline-note">
                      连接器离线：可查看描述符与申请授权，下载与接入更新会失败。
                    </div>
                  ) : null}

                  {displayMatched.length > 0 ? (
                    <div className="matched-files" data-testid="matched-files">
                      <div className="matched-files-title">命中文件（{displayMatched.length}）</div>
                      {displayMatched.map((file) => {
                        const status = effectiveAccessStatus(file, user?.user_id, project.owner.user_id);
                        return (
                          <div className="matched-file" key={file.file_id} data-testid={`matched-file-${file.file_id}`}>
                            <div className="matched-file-main">
                              <div className="matched-file-head">
                                <span className="file-path">{file.path}</span>
                                <Badge tone={file.classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(file.classification)}>
                                  {file.classification}
                                </Badge>
                                <Badge tone={accessTone(status)} testId={`matched-access-${file.file_id}`}>
                                  {accessStatusLabel(status)}
                                </Badge>
                                {file.matched_by ? (
                                  <Badge tone="purple" testId={`matched-by-${file.file_id}`}>
                                    {matchedByLabel(file.matched_by)}
                                  </Badge>
                                ) : null}
                                {file.discoverability !== 'public' ? (
                                  <Badge tone={file.discoverability === 'hidden' ? 'red' : 'amber'}>
                                    {file.discoverability === 'hidden' ? '隐藏' : '受限'}
                                  </Badge>
                                ) : null}
                              </div>
                              <p className="matched-snippet" title={file.summary}>
                                {file.snippet ?? file.summary}
                              </p>
                              <div className="file-meta">
                                <span>更新于 {formatDateTime(file.updated_at)}</span>
                                <span title={file.content_hash}>SHA-256 {file.content_hash.slice(0, 12)}…</span>
                              </div>
                            </div>
                            <div className="matched-file-side">
                              <FileAccessActions
                                file={file}
                                ownerId={project.owner.user_id}
                                onApply={(target) => setApplyTarget(target)}
                              />
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  ) : applied.q.trim() ? (
                    <div className="muted small matched-empty" data-testid="matched-empty">
                      项目摘要命中，未命中具体文件（或该文件当前不可见）。
                    </div>
                  ) : (
                    <div className="muted small matched-empty">
                      未输入关键词时不展示命中文件；可在项目详情或管理页查看可见文件。
                    </div>
                  )}
                </article>
              );
            })}
          </div>
          <Pagination
            page={result.page}
            pageSize={result.page_size}
            total={result.total}
            onChange={goToPage}
          />
        </>
      ) : null}

      {detailProjectId ? (
        <ProjectDetailModal
          projectId={detailProjectId}
          onClose={() => setDetailProjectId(null)}
          onApply={(target) => {
            setApplyTarget(target);
          }}
        />
      ) : null}

      {applyTarget && user ? (
        <ApplyAccessDialog
          target={applyTarget}
          me={user}
          onClose={() => setApplyTarget(null)}
          onCreated={() => {
            // 申请提交后刷新当前检索结果（access_status 变为 pending）
            void runSearch(applied);
            void api
              .listConnectors()
              .then((list) => setConnectors(list))
              .catch(() => undefined);
          }}
        />
      ) : null}
    </div>
  );
}
