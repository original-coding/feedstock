// 项目/文件编辑弹窗：按权限展示可编辑字段；服务端仍做最终裁决。
import { useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from './Toast';
import { describeError, fieldMessage } from '../lib/problem';
import { discoverabilityLabel, formatDateTime } from '../lib/format';
import type { EditPermissions } from '../lib/permissions';
import { parseTags, validateTags } from '../lib/validation';
import type { Discoverability, FileDetail, ProjectDetail } from '../types';
import { Field, InlineAlert, Modal, TechDetails, TechField } from './ui';

const DISCOVERABILITY_OPTIONS: Discoverability[] = ['public', 'restricted', 'hidden'];

export function EditProjectModal({
  project,
  perms,
  onClose,
  onSaved,
}: {
  project: ProjectDetail;
  perms: EditPermissions;
  onClose: () => void;
  onSaved: (detail: ProjectDetail) => void;
}) {
  const { api } = useAuth();
  const { notify } = useToast();
  const [summary, setSummary] = useState(project.project_summary);
  const [tagsInput, setTagsInput] = useState(project.tags.join(', '));
  const [discoverability, setDiscoverability] = useState<Discoverability>(project.discoverability);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [summaryError, setSummaryError] = useState<string | undefined>();
  const [tagsError, setTagsError] = useState<string | undefined>();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setSummaryError(undefined);
    setTagsError(undefined);

    const nextSummary = summary.trim();
    const nextTags = parseTags(tagsInput);
    const patch: { project_summary?: string; tags?: string[]; discoverability?: string } = {};
    if (nextSummary !== project.project_summary) patch.project_summary = nextSummary;
    if (JSON.stringify(nextTags) !== JSON.stringify(project.tags)) patch.tags = nextTags;
    if (perms.discoverability && discoverability !== project.discoverability) patch.discoverability = discoverability;

    const problems: string[] = [];
    if (patch.project_summary !== undefined) {
      if (!nextSummary) {
        setSummaryError('项目摘要不能为空');
        problems.push('项目摘要不能为空');
      } else if (nextSummary.length > 4096) {
        setSummaryError('项目摘要不能超过 4096 个字符');
        problems.push('项目摘要不能超过 4096 个字符');
      }
    }
    if (patch.tags !== undefined) {
      const tagErr = validateTags(nextTags);
      if (tagErr) {
        setTagsError(tagErr);
        problems.push(tagErr);
      }
    }
    if (Object.keys(patch).length === 0 && problems.length === 0) {
      setError('未检测到修改，请调整摘要、标签或 discoverability 后再提交');
      return;
    }
    if (problems.length > 0) {
      setError(problems.join('；'));
      return;
    }

    setBusy(true);
    try {
      const updated = await api.updateProject(project.project_id, patch);
      notify('项目已更新', 'success');
      onSaved(updated);
      onClose();
    } catch (err) {
      setError(describeError(err));
      const sErr = fieldMessage(err, 'project_summary');
      const tErr = fieldMessage(err, 'tags');
      if (sErr) setSummaryError(sErr);
      if (tErr) setTagsError(tErr);
    } finally {
      setBusy(false);
    }
  };

  const summaryChanged = summary.trim() !== project.project_summary;

  return (
    <Modal
      title="编辑项目"
      subtitle={`${project.project_name} · 更新时间 ${formatDateTime(project.updated_at)}`}
      onClose={onClose}
      size="lg"
      busy={busy}
      testId="edit-project-modal"
      footer={
        <>
          <button type="button" className="btn btn-secondary" onClick={onClose} disabled={busy} data-testid="edit-cancel">
            取消
          </button>
          <button type="submit" form="edit-project-form" className="btn btn-primary" disabled={busy} data-testid="edit-save">
            {busy ? '保存中…' : '保存修改'}
          </button>
        </>
      }
    >
      <form id="edit-project-form" className="form" onSubmit={(e) => void submit(e)} noValidate>
        {error ? (
          <InlineAlert kind="error" testId="edit-error">
            {error}
          </InlineAlert>
        ) : null}
        {!perms.discoverability ? (
          <InlineAlert kind="info" testId="edit-discoverability-hint">
            当前账号通过 manage_grants 管理该项目，只能修改摘要与标签；discoverability 只有资源所有者或管理员可以修改。
          </InlineAlert>
        ) : null}
        <Field
          label="项目摘要"
          htmlFor="edit-project-summary"
          required
          error={summaryError}
          hint={summaryChanged ? '摘要变更会重新计算语义索引；embedding 服务不可用时保存会失败。' : '摘要用于检索与展示，变更会重新计算语义索引。'}
        >
          <textarea
            id="edit-project-summary"
            className="input textarea"
            rows={5}
            value={summary}
            onChange={(e) => setSummary(e.target.value)}
            data-testid="edit-project-summary"
          />
        </Field>
        <Field label="业务标签" htmlFor="edit-project-tags" error={tagsError} hint="逗号分隔，最多 128 个、每个最多 64 字符；允许重复。保存后会按字典序排序。">
          <input
            id="edit-project-tags"
            className="input"
            type="text"
            value={tagsInput}
            onChange={(e) => setTagsInput(e.target.value)}
            placeholder="例如：运营, 周会, 财务"
            data-testid="edit-project-tags"
          />
        </Field>
        {perms.discoverability ? (
          <Field label="发现性（discoverability）" htmlFor="edit-project-discoverability" hint="hidden 为强隐藏：除所有者和管理员外不出现、旧授权也不能取原文；restricted 需要 view 授权才可见。">
            <select
              id="edit-project-discoverability"
              className="input"
              value={discoverability}
              onChange={(e) => setDiscoverability(e.target.value as Discoverability)}
              data-testid="edit-project-discoverability"
            >
              {DISCOVERABILITY_OPTIONS.map((d) => (
                <option key={d} value={d}>
                  {discoverabilityLabel(d)}（{d}）
                </option>
              ))}
            </select>
          </Field>
        ) : null}
      </form>
    </Modal>
  );
}

export function EditFileModal({
  file,
  project,
  perms,
  onClose,
  onSaved,
}: {
  file: FileDetail;
  project: ProjectDetail;
  perms: EditPermissions;
  onClose: () => void;
  onSaved: (file: FileDetail) => void;
}) {
  const { api } = useAuth();
  const { notify } = useToast();
  const [summary, setSummary] = useState(file.summary);
  const [discoverability, setDiscoverability] = useState<Discoverability>(file.discoverability);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [summaryError, setSummaryError] = useState<string | undefined>();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setSummaryError(undefined);
    const nextSummary = summary.trim();
    const patch: { summary?: string; discoverability?: string } = {};
    if (nextSummary !== file.summary) patch.summary = nextSummary;
    if (perms.discoverability && discoverability !== file.discoverability) patch.discoverability = discoverability;

    if (patch.summary !== undefined && !nextSummary) {
      setSummaryError('文件摘要不能为空');
      setError('文件摘要不能为空');
      return;
    }
    if (patch.summary !== undefined && nextSummary.length > 4096) {
      setSummaryError('文件摘要不能超过 4096 个字符');
      setError('文件摘要不能超过 4096 个字符');
      return;
    }
    if (Object.keys(patch).length === 0) {
      setError('未检测到修改，请调整摘要或 discoverability 后再提交');
      return;
    }
    setBusy(true);
    try {
      const updated = await api.updateFile(file.file_id, patch);
      notify('文件已更新', 'success');
      onSaved(updated);
      onClose();
    } catch (err) {
      setError(describeError(err));
      const sErr = fieldMessage(err, 'summary');
      if (sErr) setSummaryError(sErr);
    } finally {
      setBusy(false);
    }
  };

  const summaryChanged = summary.trim() !== file.summary;

  return (
    <Modal
      title="编辑文件"
      subtitle={`${project.project_name} / ${file.path}`}
      onClose={onClose}
      size="lg"
      busy={busy}
      testId="edit-file-modal"
      footer={
        <>
          <button type="button" className="btn btn-secondary" onClick={onClose} disabled={busy} data-testid="edit-cancel">
            取消
          </button>
          <button type="submit" form="edit-file-form" className="btn btn-primary" disabled={busy} data-testid="edit-save">
            {busy ? '保存中…' : '保存修改'}
          </button>
        </>
      }
    >
      <form id="edit-file-form" className="form" onSubmit={(e) => void submit(e)} noValidate>
        {error ? (
          <InlineAlert kind="error" testId="edit-error">
            {error}
          </InlineAlert>
        ) : null}
        {!perms.discoverability ? (
          <InlineAlert kind="info" testId="edit-discoverability-hint">
            当前账号通过 manage_grants 管理该文件，只能修改摘要；discoverability 只有资源所有者或管理员可以修改。
          </InlineAlert>
        ) : null}
        <div className="readonly-meta">
          <span>密级：{file.classification}（创建后不可修改）</span>
          <span>路径：{file.path}（文件身份，不可修改）</span>
        </div>
        <TechDetails testId="edit-file-technical-details" summary="技术详情（文件 ID / SHA-256）">
          <TechField label="文件 ID" value={file.file_id} copyValue={file.file_id} testId="edit-file-tech-id" />
          <TechField label="内容 SHA-256" value={file.content_hash} copyValue={file.content_hash} testId="edit-file-tech-sha" />
        </TechDetails>
        <Field
          label="文件摘要"
          htmlFor="edit-file-summary"
          required
          error={summaryError}
          hint={summaryChanged ? '摘要变更会重新计算该文件的语义索引，并更新文件/项目更新时间；embedding 不可用时保存会失败。' : '摘要用于检索命中与展示；第一段前 200 字会作为命中片段。'}
        >
          <textarea
            id="edit-file-summary"
            className="input textarea"
            rows={6}
            value={summary}
            onChange={(e) => setSummary(e.target.value)}
            data-testid="edit-file-summary"
          />
        </Field>
        {perms.discoverability ? (
          <Field label="发现性（discoverability）" htmlFor="edit-file-discoverability" hint="hidden 文件对非所有者/管理员不可见；restricted 需要 view 授权。">
            <select
              id="edit-file-discoverability"
              className="input"
              value={discoverability}
              onChange={(e) => setDiscoverability(e.target.value as Discoverability)}
              data-testid="edit-file-discoverability"
            >
              {DISCOVERABILITY_OPTIONS.map((d) => (
                <option key={d} value={d}>
                  {discoverabilityLabel(d)}（{d}）
                </option>
              ))}
            </select>
          </Field>
        ) : null}
        <div className="form-note">文件不支持单独删除；从接入快照移除时由接入流程自动隐藏并保留历史与授权。</div>
      </form>
    </Modal>
  );
}
