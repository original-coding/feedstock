// 申请访问（普通用户为自己）与发起授权（owner/管理员/管理者）弹窗。
import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { describeError, fieldMessage } from '../lib/problem';
import {
  canGrantResources,
  resourceKey,
  validateGrantSelection,
  type GrantCandidateResource,
  type GrantView,
} from '../lib/permissions';
import {
  validateDays,
  validateGrantPurpose,
} from '../lib/validation';
import { grantActionLabel, grantStateLabel } from '../lib/format';
import { loadDirectoryData } from '../lib/directory';
import { userOptionLabel } from '../lib/userPicker';
import type {
  Classification,
  Grant,
  GrantAction,
  Group,
  ProjectCard,
  ProjectDetail,
  ResourceRef,
  SubjectRef,
  User,
} from '../types';
import { Field, InlineAlert, Loading, Modal } from './ui';
import { UserCombobox } from './UserCombobox';
import { useToast } from './Toast';

export interface ApplyTarget {
  resources: ResourceRef[];
  label: string;
  classifications: Classification[];
  ownerId?: string;
}

// ---------------------------------------------------------------------------
// 申请访问
// ---------------------------------------------------------------------------

export function ApplyAccessDialog({
  target,
  me,
  onClose,
  onCreated,
}: {
  target: ApplyTarget;
  me: User;
  onClose: () => void;
  onCreated: (grant: Grant) => void;
}) {
  const { api } = useAuth();
  const { notify } = useToast();
  const allL1 = target.classifications.length > 0 && target.classifications.every((c) => c === 'L1');
  const [action, setAction] = useState<GrantAction>(allL1 ? 'view' : 'fetch_raw');
  const [purpose, setPurpose] = useState('');
  const [days, setDays] = useState('90');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [purposeError, setPurposeError] = useState<string | undefined>();
  const [daysError, setDaysError] = useState<string | undefined>();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setPurposeError(undefined);
    setDaysError(undefined);
    const purposeErr = validateGrantPurpose(purpose);
    const daysNum = Number(days);
    const daysErr = validateDays(daysNum);
    const selErr = validateGrantSelection(target.classifications.map((classification) => ({ classification })), action);
    if (purposeErr) setPurposeError(purposeErr);
    if (daysErr) setDaysError(daysErr);
    if (purposeErr || daysErr || selErr) {
      setError([selErr, purposeErr, daysErr].filter(Boolean).join('；'));
      return;
    }
    setBusy(true);
    try {
      const grant = await api.createGrant({
        resources: target.resources,
        subject: { type: 'user', id: me.user_id },
        action,
        purpose: purpose.trim(),
        expires_in_days: daysNum,
      });
      notify(
        grant.state === 'active'
          ? '申请已直接生效'
          : '访问申请已提交，等待资源所有者审批（待审批 7 天内有效）',
        'success',
      );
      onCreated(grant);
      onClose();
    } catch (err) {
      setError(describeError(err));
      setPurposeError(fieldMessage(err, 'purpose'));
      setDaysError(fieldMessage(err, 'expires_in_days'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title="申请访问"
      subtitle="普通用户只能为自己申请；提交后由资源所有者审批。"
      onClose={onClose}
      size="md"
      busy={busy}
      testId="apply-dialog"
      footer={
        <>
          <button type="button" className="btn btn-secondary" onClick={onClose} disabled={busy} data-testid="apply-cancel">
            取消
          </button>
          <button type="submit" form="apply-form" className="btn btn-primary" disabled={busy} data-testid="apply-submit">
            {busy ? '提交中…' : '提交申请'}
          </button>
        </>
      }
    >
      <form id="apply-form" className="form" onSubmit={(e) => void submit(e)} noValidate>
        {error ? (
          <InlineAlert kind="error" testId="apply-error">
            {error}
          </InlineAlert>
        ) : null}
        <div className="resource-preview">
          <div className="resource-preview-label">申请资源</div>
          <div className="resource-preview-value" data-testid="apply-resource">
            {target.label}
          </div>
          <div className="resource-preview-meta">
            密级：{target.classifications.join(' / ')}
            {target.ownerId ? ` · 资源所有者审批` : ''}
          </div>
        </div>
        <Field label="申请动作" htmlFor="apply-action" hint="获取原文用于下载 L2 文件；仅查看描述符用于受限资源可见性。">
          <select id="apply-action" className="input" value={action} onChange={(e) => setAction(e.target.value as GrantAction)} data-testid="apply-action">
            <option value="fetch_raw" disabled={allL1}>
              获取原文（fetch_raw）
            </option>
            <option value="view">查看描述符（view）</option>
          </select>
        </Field>
        <Field label="用途说明" htmlFor="apply-purpose" required error={purposeError} hint="资源所有者会依据用途说明审批，请说明业务场景与使用范围。">
          <textarea
            id="apply-purpose"
            className="input textarea"
            rows={3}
            maxLength={1024}
            placeholder="例如：用于运营周会材料汇总与回款分析"
            value={purpose}
            onChange={(e) => setPurpose(e.target.value)}
            data-testid="apply-purpose"
          />
        </Field>
        <Field
          label="申请有效期（天）"
          htmlFor="apply-days"
          error={daysError}
          hint="批准后生效，默认 90 天；待审批申请 7 天未处理自动过期。"
        >
          <input
            id="apply-days"
            className="input input-narrow"
            type="number"
            min={1}
            max={3650}
            value={days}
            onChange={(e) => setDays(e.target.value)}
            data-testid="apply-days"
          />
        </Field>
        <div className="form-note">
          申请人：{me.display_name}（{me.username}） · 授权生效后仅用于本人访问，不会获得转授权限。
        </div>
      </form>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// 发起授权
// ---------------------------------------------------------------------------

export interface FixedGrantContext {
  resources: GrantCandidateResource[];
  grantable: boolean;
  note?: string;
}

export function CreateGrantDialog({
  me,
  isAdmin,
  fixed,
  onClose,
  onCreated,
}: {
  me: User;
  isAdmin: boolean;
  fixed?: FixedGrantContext;
  onClose: () => void;
  onCreated: (grant: Grant) => void;
}) {
  const { api } = useAuth();
  const { notify } = useToast();

  const [depsLoading, setDepsLoading] = useState(true);
  const [depsError, setDepsError] = useState<string | null>(null);
  const [projects, setProjects] = useState<ProjectCard[]>([]);
  const [grants, setGrants] = useState<GrantView[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [users, setUsers] = useState<User[]>([]);

  const [mode, setMode] = useState<'project' | 'file'>('project');
  const [selected, setSelected] = useState<GrantCandidateResource[]>(fixed?.resources ?? []);
  const [fileProjectId, setFileProjectId] = useState('');
  const [fileDetail, setFileDetail] = useState<ProjectDetail | null>(null);
  const [fileLoading, setFileLoading] = useState(false);
  const [fileError, setFileError] = useState<string | null>(null);

  const [subjectType, setSubjectType] = useState<'user' | 'group'>('user');
  const [subjectUserId, setSubjectUserId] = useState('');
  const [subjectUserInput, setSubjectUserInput] = useState('');
  const [subjectGroupId, setSubjectGroupId] = useState('');
  const [action, setAction] = useState<GrantAction>('fetch_raw');
  const [purpose, setPurpose] = useState('');
  const [days, setDays] = useState('90');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [purposeError, setPurposeError] = useState<string | undefined>();
  const [daysError, setDaysError] = useState<string | undefined>();
  const [subjectError, setSubjectError] = useState<string | undefined>();

  const selectableUsers = useMemo(
    () => users.filter((u) => u.enabled && u.user_id !== me.user_id),
    [users, me.user_id],
  );

  // 加载依赖：项目列表、授权（判断管理权）、组、用户（管理员全部；资源所有者/管理者可获取授权候选人；其余回退自己与所拥有组成员）
  useEffect(() => {
    let cancelled = false;
    (async () => {
      setDepsLoading(true);
      setDepsError(null);
      try {
        const [projectItems, grantItems, directory] = await Promise.all([
          fixed ? Promise.resolve([]) : api.search({ page_size: 200, page: 1 }).then((p) => p.items),
          api.listGrants() as Promise<GrantView[]>,
          loadDirectoryData(api, me, isAdmin),
        ]);
        if (cancelled) return;
        setProjects(projectItems);
        setGrants(grantItems);
        setGroups(directory.groups);
        setUsers(directory.users);
      } catch (err) {
        if (!cancelled) setDepsError(describeError(err));
      } finally {
        if (!cancelled) setDepsLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api, fixed, isAdmin, me]);

  // 文件模式下加载所选项目详情
  useEffect(() => {
    if (fixed || mode !== 'file' || !fileProjectId) {
      setFileDetail(null);
      setFileError(null);
      return;
    }
    let cancelled = false;
    (async () => {
      setFileLoading(true);
      setFileError(null);
      setFileDetail(null);
      try {
        const detail = await api.getProject(fileProjectId);
        if (!cancelled) setFileDetail(detail);
      } catch (err) {
        if (!cancelled) setFileError(describeError(err));
      } finally {
        if (!cancelled) setFileLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api, fixed, mode, fileProjectId]);

  const now = Date.now();

  const projectCandidates = useMemo<GrantCandidateResource[]>(
    () =>
      projects.map((p) => ({
        ref: { type: 'project', id: p.project_id },
        projectId: p.project_id,
        ownerId: p.owner.user_id,
        classification: p.project_max_classification,
        label: p.project_name,
        detail: `所有者 ${p.owner.display_name} · 最高密级 ${p.project_max_classification} · ${p.connector_online ? '连接器在线' : '连接器离线'}`,
      })),
    [projects],
  );

  const manageableProjects = useMemo(
    () => projectCandidates.filter((c) => canGrantResources(grants, me, [c], now)),
    [projectCandidates, grants, me, now],
  );

  const projectOwnerMap = useMemo(() => {
    const map = new Map<string, { ownerId: string; projectName: string }>();
    for (const p of projects) map.set(p.project_id, { ownerId: p.owner.user_id, projectName: p.project_name });
    if (fileDetail) map.set(fileDetail.project_id, { ownerId: fileDetail.owner.user_id, projectName: fileDetail.project_name });
    return map;
  }, [projects, fileDetail]);

  const fileCandidates = useMemo<GrantCandidateResource[]>(() => {
    if (!fileDetail) return [];
    const info = projectOwnerMap.get(fileDetail.project_id);
    if (!info) return [];
    return fileDetail.files.map((f) => ({
      ref: { type: 'file', id: f.file_id },
      projectId: fileDetail.project_id,
      ownerId: info.ownerId,
      classification: f.classification,
      label: f.path,
      detail: `${info.projectName} · ${f.classification} · 摘要：${f.summary.slice(0, 60)}${f.summary.length > 60 ? '…' : ''}`,
    }));
  }, [fileDetail, projectOwnerMap]);

  const manageableFiles = useMemo(
    () => fileCandidates.filter((c) => canGrantResources(grants, me, [c], now)),
    [fileCandidates, grants, me, now],
  );

  const fixedSelected = useMemo(() => fixed?.resources ?? [], [fixed]);
  const effectiveSelected = fixed ? fixedSelected : selected;

  const canGrantManage = useMemo(() => {
    if (isAdmin) return true;
    return effectiveSelected.length > 0 && effectiveSelected.every((r) => r.ownerId === me.user_id);
  }, [isAdmin, effectiveSelected, me.user_id]);

  useEffect(() => {
    if (action === 'manage_grants' && !canGrantManage) setAction('view');
  }, [action, canGrantManage]);

  const toggleResource = useCallback((candidate: GrantCandidateResource, checked: boolean) => {
    setSelected((list) => {
      const key = resourceKey(candidate.ref);
      if (checked) {
        if (list.some((r) => resourceKey(r.ref) === key)) return list;
        return [...list, candidate];
      }
      return list.filter((r) => resourceKey(r.ref) !== key);
    });
  }, []);

  const switchMode = (next: 'project' | 'file') => {
    if (mode === next) return;
    setMode(next);
    setSelected([]);
    setFileProjectId('');
    setFileDetail(null);
    setError(null);
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setPurposeError(undefined);
    setDaysError(undefined);
    setSubjectError(undefined);

    const problems: string[] = [];
    if (!fixed && effectiveSelected.length === 0) problems.push('请选择至少一个资源');
    const selErr =
      effectiveSelected.length > 0
        ? validateGrantSelection(
            effectiveSelected.map((r) => ({ classification: r.classification })),
            action,
          )
        : null;
    if (selErr) problems.push(selErr);

    let subject: SubjectRef | null = null;
    if (subjectType === 'user') {
      const id = subjectUserId.trim();
      if (!id) {
        setSubjectError('请选择被授权用户');
        problems.push('请选择被授权用户');
      } else if (id === me.user_id) {
        setSubjectError('不能给自己授权');
        problems.push('不能给自己授权；如需访问请申请访问或由资源所有者发起');
      } else {
        subject = { type: 'user', id };
      }
    } else {
      if (!subjectGroupId) {
        setSubjectError('请选择被授权用户组');
        problems.push('请选择被授权用户组');
      } else {
        subject = { type: 'group', id: subjectGroupId };
      }
    }

    if (action === 'manage_grants' && !canGrantManage) {
      problems.push('只有资源所有者或管理员可以授予 manage_grants 管理权');
    }

    const purposeErr = validateGrantPurpose(purpose);
    const daysNum = Number(days);
    const daysErr = validateDays(daysNum);
    if (purposeErr) setPurposeError(purposeErr);
    if (daysErr) setDaysError(daysErr);
    if (purposeErr) problems.push(purposeErr);
    if (daysErr) problems.push(daysErr);

    if (problems.length > 0 || !subject) {
      setError(problems.join('；'));
      return;
    }

    setBusy(true);
    try {
      const grant = await api.createGrant({
        resources: effectiveSelected.map((r) => r.ref),
        subject,
        action,
        purpose: purpose.trim(),
        expires_in_days: daysNum,
      });
      notify(
        grant.state === 'active'
          ? `授权已生效（${grantStateLabel(grant.state)}）`
          : '授权申请已提交，等待资源所有者审批（待审批 7 天内有效）',
        'success',
      );
      onCreated(grant);
      onClose();
    } catch (err) {
      setError(describeError(err));
      setPurposeError(fieldMessage(err, 'purpose'));
      setDaysError(fieldMessage(err, 'expires_in_days'));
    } finally {
      setBusy(false);
    }
  };

  const noGrantableResources =
    !fixed && !depsLoading && !depsError && manageableProjects.length === 0;

  return (
    <Modal
      title="发起授权"
      subtitle={
        fixed
          ? '由资源所有者、管理员或有效 manage_grants 持有者发起；普通授权仍需资源所有者批准。'
          : '选择可管理的项目或文件、被授权对象、动作与期限。普通用户请在发现页申请访问。'
      }
      onClose={onClose}
      size="lg"
      busy={busy}
      testId="grant-dialog"
      footer={
        <>
          <button type="button" className="btn btn-secondary" onClick={onClose} disabled={busy} data-testid="grant-cancel">
            取消
          </button>
          <button type="submit" form="grant-form" className="btn btn-primary" disabled={busy} data-testid="grant-submit">
            {busy ? '提交中…' : '提交授权'}
          </button>
        </>
      }
    >
      {depsLoading ? (
        <Loading label="正在加载可授权资源与用户组…" />
      ) : (
        <form id="grant-form" className="form" onSubmit={(e) => void submit(e)} noValidate>
          {error ? (
            <InlineAlert kind="error" testId="grant-error">
              {error}
            </InlineAlert>
          ) : null}
          {depsError ? (
            <InlineAlert kind="error" testId="grant-deps-error">
              加载依赖数据失败：{depsError}
            </InlineAlert>
          ) : null}

          <section className="form-section">
            <h3 className="form-section-title">1. 选择资源</h3>
            {fixed ? (
              <>
                {fixed.note ? <div className="form-note">{fixed.note}</div> : null}
                {!fixed.grantable ? (
                  <InlineAlert kind="warning" testId="grant-not-grantable">
                    当前账号对该资源没有授权管理权（需要资源所有者、管理员或有效 manage_grants）。
                  </InlineAlert>
                ) : null}
                <ul className="selected-resource-list" data-testid="grant-fixed-resources">
                  {fixedSelected.map((r) => (
                    <li key={resourceKey(r.ref)}>
                      <span className="resource-name">
                        {r.label ?? (r.ref.type === 'project' ? '项目（未解析）' : '文件（未解析）')}
                      </span>
                      <span className="badge badge-blue">{r.classification}</span>
                      {r.detail ? <span className="muted small"> {r.detail}</span> : null}
                    </li>
                  ))}
                </ul>
              </>
            ) : noGrantableResources && mode === 'project' ? (
              <InlineAlert kind="info" testId="grant-no-resources">
                没有可主动授权的项目：只有资源所有者、管理员或持有有效 manage_grants 的用户可以主动授权。普通用户请在「发现」或项目详情中申请访问；如需管理某文件授权，可切换到“文件”并按项目查看。
              </InlineAlert>
            ) : (
              <>
                <div className="segmented" role="tablist" aria-label="资源类型">
                  <button
                    type="button"
                    role="tab"
                    aria-selected={mode === 'project'}
                    className={`segmented-btn ${mode === 'project' ? 'active' : ''}`}
                    onClick={() => switchMode('project')}
                    data-testid="grant-mode-project"
                  >
                    按项目
                  </button>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={mode === 'file'}
                    className={`segmented-btn ${mode === 'file' ? 'active' : ''}`}
                    onClick={() => switchMode('file')}
                    data-testid="grant-mode-file"
                  >
                    按文件
                  </button>
                </div>

                {mode === 'project' ? (
                  manageableProjects.length === 0 ? (
                    <InlineAlert kind="info" testId="grant-no-projects">
                      没有可主动授权的项目。普通用户请在发现页申请访问；持有文件级 manage_grants 的用户可切换到“按文件”。
                    </InlineAlert>
                  ) : (
                    <div className="check-list" data-testid="grant-project-list">
                      {manageableProjects.map((c) => {
                        const key = resourceKey(c.ref);
                        const checked = selected.some((r) => resourceKey(r.ref) === key);
                        return (
                          <label key={key} className={`check-row ${checked ? 'checked' : ''}`}>
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={(e) => toggleResource(c, e.target.checked)}
                              data-testid={`grant-project-${c.projectId}`}
                            />
                            <span className="check-body">
                              <span className="check-title">
                                {c.label} <span className="badge badge-blue">{c.classification}</span>
                              </span>
                              <span className="check-detail">{c.detail}</span>
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  )
                ) : (
                  <>
                    <Field
                      label="项目"
                      htmlFor="grant-file-project"
                      hint="仅可选择你是所有者/管理员，或持有有效 manage_grants 的文件。"
                    >
                      <select
                        id="grant-file-project"
                        className="input"
                        value={fileProjectId}
                        onChange={(e) => {
                          setFileProjectId(e.target.value);
                          setSelected([]);
                        }}
                        data-testid="grant-project-select"
                      >
                        <option value="">请选择项目…</option>
                        {projects.map((p) => (
                          <option key={p.project_id} value={p.project_id}>
                            {p.project_name}（所有者 {p.owner.display_name}）
                          </option>
                        ))}
                      </select>
                    </Field>
                    {fileLoading ? <Loading label="正在加载文件列表…" /> : null}
                    {fileError ? (
                      <InlineAlert kind="error" testId="grant-file-error">
                        {fileError}
                      </InlineAlert>
                    ) : null}
                    {fileDetail && !fileLoading ? (
                      manageableFiles.length === 0 ? (
                        <InlineAlert kind="info" testId="grant-no-files">
                          该项目下没有你可管理的文件（需要是资源所有者、管理员或持有覆盖该文件的有效 manage_grants）。
                        </InlineAlert>
                      ) : (
                        <div className="check-list" data-testid="grant-file-list">
                          {manageableFiles.map((c) => {
                            const key = resourceKey(c.ref);
                            const checked = selected.some((r) => resourceKey(r.ref) === key);
                            return (
                              <label key={key} className={`check-row ${checked ? 'checked' : ''}`}>
                                <input
                                  type="checkbox"
                                  checked={checked}
                                  onChange={(e) => toggleResource(c, e.target.checked)}
                                  data-testid={`grant-file-${c.ref.id}`}
                                />
                                <span className="check-body">
                                  <span className="check-title">
                                    {c.label} <span className="badge badge-blue">{c.classification}</span>
                                  </span>
                                  <span className="check-detail">{c.detail}</span>
                                </span>
                              </label>
                            );
                          })}
                        </div>
                      )
                    ) : null}
                  </>
                )}
                {selected.length > 0 ? (
                  <div className="selection-summary" data-testid="grant-selection-summary">
                    已选择 {selected.length} 个资源：
                    {selected.map((r) => (
                      <span key={resourceKey(r.ref)} className="chip">
                        {r.label ?? (r.ref.type === 'project' ? '项目（未解析）' : '文件（未解析）')}
                        <span className="chip-meta"> {r.classification}</span>
                      </span>
                    ))}
                  </div>
                ) : null}
              </>
            )}
          </section>

          <section className="form-section">
            <h3 className="form-section-title">2. 被授权对象</h3>
            <div className="radio-row" role="radiogroup" aria-label="被授权对象类型">
              <label className="radio-label">
                <input
                  type="radio"
                  name="grant-subject-type"
                  checked={subjectType === 'user'}
                  onChange={() => {
                    setSubjectType('user');
                    setSubjectError(undefined);
                  }}
                  data-testid="grant-subject-type-user"
                />
                个人
              </label>
              <label className="radio-label">
                <input
                  type="radio"
                  name="grant-subject-type"
                  checked={subjectType === 'group'}
                  onChange={() => {
                    setSubjectType('group');
                    setSubjectError(undefined);
                  }}
                  data-testid="grant-subject-type-group"
                />
                用户组（成员动态生效）
              </label>
            </div>
            {subjectType === 'user' ? (
              <Field
                label="被授权用户"
                htmlFor="grant-subject-user-id"
                required
                error={subjectError}
                hint="按姓名或用户名搜索（也可粘贴用户 ID）；输入无匹配时显示全部可选用户。不能给自己授权。"
              >
                <UserCombobox
                  id="grant-subject-user-id"
                  users={selectableUsers}
                  value={subjectUserId}
                  inputValue={subjectUserInput}
                  onInputChange={(text) => {
                    setSubjectUserInput(text);
                    setSubjectUserId('');
                    setSubjectError(undefined);
                  }}
                  onSelect={(u) => {
                    setSubjectUserId(u.user_id);
                    setSubjectUserInput(userOptionLabel(u));
                    setSubjectError(undefined);
                  }}
                  placeholder="输入姓名或用户名搜索（支持粘贴用户 ID）"
                  ariaLabel="搜索被授权用户"
                  emptyText="暂无可授权用户"
                  inputTestId="grant-subject-user-id"
                  dropdownTestId="grant-subject-user-dropdown"
                  optionTestId="grant-subject-user-option"
                  noMatchTestId="grant-subject-user-no-match"
                  emptyTestId="grant-subject-user-empty"
                />
              </Field>
            ) : (
              <Field
                label="用户组"
                htmlFor="grant-subject-group"
                required
                error={subjectError}
                hint={groups.length === 0 ? '暂无用户组，请联系管理员创建。' : '组授权对当前和未来成员动态生效；离组立即失效。'}
              >
                <select
                  id="grant-subject-group"
                  className="input"
                  value={subjectGroupId}
                  onChange={(e) => setSubjectGroupId(e.target.value)}
                  data-testid="grant-subject-group"
                >
                  <option value="">请选择用户组…</option>
                  {groups.map((g) => (
                    <option key={g.group_id} value={g.group_id}>
                      {g.name}（owner：{g.owner.display_name}）
                    </option>
                  ))}
                </select>
              </Field>
            )}
            <div className="form-note">不能给自己或自己所在组授权；审批人不得是受益人，服务端会再次校验。</div>
          </section>

          <section className="form-section">
            <h3 className="form-section-title">3. 动作、用途与期限</h3>
            <div className="form-grid">
              <Field
                label="授权动作"
                htmlFor="grant-action"
                hint={
                  canGrantManage
                    ? 'manage_grants 仅资源所有者或管理员可授予；批量 view/fetch_raw 需同密级，fetch_raw 仅 L2。'
                    : '当前选择下只能授予 view 或 fetch_raw；manage_grants 仅资源所有者或管理员可授予。'
                }
              >
                <select
                  id="grant-action"
                  className="input"
                  value={action}
                  onChange={(e) => setAction(e.target.value as GrantAction)}
                  data-testid="grant-action"
                >
                  <option value="view">{grantActionLabel('view')}（view）</option>
                  <option value="fetch_raw">{grantActionLabel('fetch_raw')}（fetch_raw）</option>
                  <option value="manage_grants" disabled={!canGrantManage}>
                    {grantActionLabel('manage_grants')}（manage_grants）
                  </option>
                </select>
              </Field>
              <Field
                label="授权有效期（天）"
                htmlFor="grant-days"
                error={daysError}
                hint="批准后生效，默认 90 天；待审批 7 天未处理自动过期。"
              >
                <input
                  id="grant-days"
                  className="input"
                  type="number"
                  min={1}
                  max={3650}
                  value={days}
                  onChange={(e) => setDays(e.target.value)}
                  data-testid="grant-days"
                />
              </Field>
            </div>
            <Field label="用途说明" htmlFor="grant-purpose" required error={purposeError} hint="记录授权目的，便于审批与审计追溯。">
              <textarea
                id="grant-purpose"
                className="input textarea"
                rows={3}
                maxLength={1024}
                placeholder="例如：运营周会数据汇总"
                value={purpose}
                onChange={(e) => setPurpose(e.target.value)}
                data-testid="grant-purpose"
              />
            </Field>
            <div className="form-note">
              普通授权一律先生成待审批记录，由资源所有者批准后生效；manage_grants 对 L1 资源可直接生效。授权动作提交后不可修改，撤销后需重新发起。
            </div>
          </section>
        </form>
      )}
    </Modal>
  );
}
