// 项目详情弹窗（发现页使用）：展示项目元数据、可见文件与文件级访问状态/操作。
import { useCallback, useEffect, useState } from 'react';
import { useAuth } from '../auth/AuthProvider';
import {
  accessStatusLabel,
  accessSummaryLabel,
  classificationTitle,
  connectorLabel,
  discoverabilityLabel,
  effectiveAccessStatus,
  formatDateTime,
} from '../lib/format';
import { describeError } from '../lib/problem';
import type { AccessStatus, ProjectDetail } from '../types';
import { Badge, ErrorState, InlineAlert, Loading, Modal, TechDetails, TechField } from './ui';
import { FileAccessActions } from './FileAccessActions';
import type { ApplyTarget } from './GrantDialogs';
import { Link } from '../router/router';

function accessTone(status: AccessStatus): 'green' | 'blue' | 'amber' | 'gray' {
  switch (status) {
    case 'owner':
      return 'green';
    case 'direct':
      return 'green';
    case 'granted':
      return 'blue';
    case 'pending':
      return 'amber';
    case 'requestable':
      return 'gray';
  }
}

export function ProjectDetailModal({
  projectId,
  onClose,
  onApply,
}: {
  projectId: string;
  onClose: () => void;
  onApply: (target: ApplyTarget) => void;
}) {
  const { api, user } = useAuth();
  const [detail, setDetail] = useState<ProjectDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const result = await api.getProject(projectId);
      setDetail(result);
    } catch (err) {
      setError(describeError(err));
    } finally {
      setLoading(false);
    }
  }, [api, projectId]);

  useEffect(() => {
    void load();
  }, [load]);

  const meId = user?.user_id;
  const isOwner = !!detail && !!meId && detail.owner.user_id === meId;
  const canApplyProject =
    !!detail && !isOwner && detail.project_max_classification === 'L2';
  const connectorName = detail ? connectorLabel(detail.connector_name, detail.connector_owner) : '';

  return (
    <Modal
      title={detail ? detail.project_name : '项目详情'}
      subtitle={
        detail
          ? `所有者：${detail.owner.display_name} · 连接器：${connectorName} · 更新于 ${formatDateTime(detail.updated_at)}`
          : undefined
      }
      onClose={onClose}
      size="xl"
      testId="project-detail-modal"
      footer={
        <>
          <Link to={`/manage?project_id=${encodeURIComponent(projectId)}`} className="btn btn-secondary" data-testid="detail-open-manage">
            在管理页打开
          </Link>
          <button type="button" className="btn btn-primary" onClick={onClose} data-testid="detail-close">
            关闭
          </button>
        </>
      }
    >
      {loading ? <Loading label="正在加载项目详情…" /> : null}
      {error ? <ErrorState title="无法加载项目详情" message={error} onRetry={() => void load()} /> : null}
      {detail ? (
        <div className="detail-content">
          {!detail.connector_online ? (
            <InlineAlert kind="warning" testId="detail-offline-alert">
              连接器当前离线：可查看描述符与申请授权，但暂时无法下载原文或更新内容。
            </InlineAlert>
          ) : null}
          <div className="detail-meta-grid">
            <div>
              <span className="meta-label">连接器</span>
              <span className="meta-value" title={`连接器 ID：${detail.connector_id}`} data-testid="detail-connector-label">
                {connectorName}
                <Badge tone={detail.connector_online ? 'green' : 'red'} testId="detail-connector-status">
                  {detail.connector_online ? '在线' : '离线'}
                </Badge>
              </span>
            </div>
            <div>
              <span className="meta-label">所有者</span>
              <span className="meta-value">{detail.owner.display_name}</span>
            </div>
            <div>
              <span className="meta-label">最高密级</span>
              <span className="meta-value">
                <Badge tone={detail.project_max_classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(detail.project_max_classification)}>
                  {detail.project_max_classification}
                </Badge>
              </span>
            </div>
            <div>
              <span className="meta-label">发现性</span>
              <span className="meta-value">
                <Badge tone={detail.discoverability === 'hidden' ? 'red' : detail.discoverability === 'restricted' ? 'amber' : 'green'}>
                  {discoverabilityLabel(detail.discoverability)}
                </Badge>
              </span>
            </div>
            <div>
              <span className="meta-label">更新时间</span>
              <span className="meta-value">{formatDateTime(detail.updated_at)}</span>
            </div>
            <div>
              <span className="meta-label">文件数</span>
              <span className="meta-value">{detail.files.length}</span>
            </div>
          </div>

          <TechDetails testId="detail-technical-details" summary="技术详情（项目/文件/连接器 ID 与 SHA-256）">
            <TechField label="项目 ID" value={detail.project_id} copyValue={detail.project_id} testId="detail-tech-project-id" />
            <TechField label="连接器 ID" value={detail.connector_id} copyValue={detail.connector_id} testId="detail-tech-connector-id" />
            {detail.files.map((file) => (
              <div key={file.file_id} className="tech-group" data-testid={`detail-tech-file-${file.file_id}`}>
                <TechField
                  label={`文件 ID（${file.path}）`}
                  value={file.file_id}
                  copyValue={file.file_id}
                  testId={`detail-tech-file-id-${file.file_id}`}
                />
                <TechField
                  label="SHA-256"
                  value={file.content_hash}
                  copyValue={file.content_hash}
                  testId={`detail-tech-file-sha-${file.file_id}`}
                />
              </div>
            ))}
          </TechDetails>

          <section className="detail-section">
            <h4>项目摘要</h4>
            <p className="pre-wrap">{detail.project_summary}</p>
            {detail.tags.length > 0 ? (
              <div className="tag-row">
                {detail.tags.map((tag, i) => (
                  <span key={`${tag}-${i}`} className="tag">
                    #{tag}
                  </span>
                ))}
              </div>
            ) : (
              <span className="muted">无标签</span>
            )}
          </section>

          <section className="detail-section">
            <div className="detail-section-head">
              <h4>可见文件（{detail.files.length}）</h4>
              {canApplyProject ? (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={() =>
                    onApply({
                      resources: [{ type: 'project', id: detail.project_id }],
                      label: `项目：${detail.project_name}（全部文件）`,
                      classifications: [detail.project_max_classification],
                      ownerId: detail.owner.user_id,
                    })
                  }
                  data-testid="apply-project-btn"
                  title="对整个项目申请获取原文；批准后覆盖项目内所有文件。"
                >
                  申请项目访问（获取原文）
                </button>
              ) : null}
            </div>
            {detail.files.length === 0 ? (
              <div className="muted">当前没有可见文件。</div>
            ) : (
              <div className="file-table" data-testid="detail-files">
                {detail.files.map((file) => {
                  const status = effectiveAccessStatus(file, meId, detail.owner.user_id);
                  return (
                    <div className="file-row" key={file.file_id} data-testid={`detail-file-${file.file_id}`}>
                      <div className="file-row-main">
                        <div className="file-row-head">
                          <span className="file-path">{file.path}</span>
                          <Badge tone={file.classification === 'L2' ? 'amber' : 'teal'} title={classificationTitle(file.classification)}>
                            {file.classification}
                          </Badge>
                          <Badge tone={accessTone(status)} title={`访问状态：${accessStatusLabel(status)}`} testId={`detail-access-${file.file_id}`}>
                            {accessStatusLabel(status)}
                          </Badge>
                          <Badge tone={file.discoverability === 'hidden' ? 'red' : file.discoverability === 'restricted' ? 'amber' : 'gray'}>
                            {discoverabilityLabel(file.discoverability)}
                          </Badge>
                        </div>
                        <p className="file-summary">{file.summary}</p>
                        <div className="file-meta">
                          <span>更新于 {formatDateTime(file.updated_at)}</span>
                          <span title={file.content_hash}>SHA-256 {file.content_hash.slice(0, 12)}…</span>
                        </div>
                      </div>
                      <div className="file-row-side">
                        <FileAccessActions file={file} ownerId={detail.owner.user_id} onApply={onApply} />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
          <div className="muted small">
            访问状态汇总（当前项目）：{accessSummaryLabel(accessSummaryFor(detail.files, meId, detail.owner.user_id))}
          </div>
        </div>
      ) : null}
    </Modal>
  );
}

function accessSummaryFor(
  files: Array<{ classification: 'L1' | 'L2'; access_status?: AccessStatus }>,
  meId: string | undefined,
  ownerId: string,
): 'direct' | 'partial' | 'requestable' {
  if (files.length === 0) return 'requestable';
  const statuses = files.map((f) => effectiveAccessStatus(f, meId, ownerId));
  if (statuses.every((s) => s === 'owner' || s === 'direct' || s === 'granted')) return 'direct';
  if (statuses.some((s) => s === 'owner' || s === 'direct' || s === 'granted')) return 'partial';
  return 'requestable';
}
