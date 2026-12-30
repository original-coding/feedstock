// 授权/待办卡片：展示资源、对象、动作、状态、用途、期限与操作入口。
// 主区域只展示名称/路径等业务信息；授权 ID、资源/主体原始 ID 收进“技术详情”。
import type { ReactNode } from 'react';
import { formatDateTime, grantActionLabel, grantStateLabel } from '../lib/format';
import type { ResolvedResource } from '../lib/grantResources';
import type { Grant, GrantState } from '../types';
import { Badge, TechDetails, TechField, type BadgeTone } from './ui';

export function grantStateTone(state: GrantState): BadgeTone {
  switch (state) {
    case 'active':
      return 'green';
    case 'pending':
      return 'amber';
    case 'rejected':
      return 'red';
    case 'revoked':
      return 'gray';
    case 'expired':
      return 'gray';
  }
}

export function actionTone(action: string): BadgeTone {
  switch (action) {
    case 'fetch_raw':
      return 'purple';
    case 'manage_grants':
      return 'blue';
    default:
      return 'teal';
  }
}

export interface GrantSubjectView {
  kind: 'user' | 'group';
  name: string;
  raw: string;
  unresolved?: boolean;
}

export function GrantCard({
  grant,
  resolved,
  subject,
  actions,
  testId = 'grant-card',
  approveHint,
}: {
  grant: Grant;
  resolved: ResolvedResource[];
  subject: GrantSubjectView;
  actions?: ReactNode;
  testId?: string;
  approveHint?: ReactNode;
}) {
  const expiresLabel = grant.state === 'pending' ? '待审批截止' : '到期时间';
  return (
    <article
      className={`grant-card ${grant.state === 'pending' ? 'grant-pending' : ''}`}
      data-testid={testId}
      data-grant-id={grant.grant_id}
      data-grant-state={grant.state}
    >
      <div className="grant-card-head">
        <div className="grant-badges">
          <Badge tone={grantStateTone(grant.state)} testId="grant-state">
            {grantStateLabel(grant.state)}
          </Badge>
          <Badge tone={actionTone(grant.action)} testId="grant-action">
            {grantActionLabel(grant.action)}
          </Badge>
          <Badge tone="gray">{grant.resources.length} 个资源</Badge>
        </div>
      </div>

      <div className="grant-resources">
        {resolved.map((r, i) => (
          <div className="grant-resource" key={`${r.ref.type}-${r.ref.id}-${i}`}>
            <div className="grant-resource-head">
              <span className="resource-name" data-testid="grant-resource-label">
                {r.label}
              </span>
              {r.classification ? <Badge tone={r.classification === 'L2' ? 'amber' : 'teal'}>{r.classification}</Badge> : null}
              {!r.resolved ? <Badge tone="gray">不可见</Badge> : null}
            </div>
            {r.detail ? <div className="grant-resource-detail">{r.detail}</div> : null}
          </div>
        ))}
      </div>

      <dl className="grant-meta">
        <div>
          <dt>{subject.kind === 'group' ? '被授权组' : '申请人 / 受益人'}</dt>
          <dd data-testid="grant-subject" title={subject.raw}>
            {subject.name}
          </dd>
        </div>
        <div>
          <dt>用途</dt>
          <dd data-testid="grant-purpose">{grant.purpose}</dd>
        </div>
        <div>
          <dt>发起时间</dt>
          <dd>{formatDateTime(grant.created_at)}</dd>
        </div>
        <div>
          <dt>{expiresLabel}</dt>
          <dd data-testid="grant-expires">{formatDateTime(grant.expires_at)}</dd>
        </div>
        {grant.requested_days ? (
          <div>
            <dt>申请期限</dt>
            <dd data-testid="grant-requested-days">{grant.requested_days} 天</dd>
          </div>
        ) : null}
        {grant.decided_at || grant.decided_by ? (
          <div>
            <dt>审批信息</dt>
            <dd>
              {grant.decided_by ? `${grant.decided_by.display_name} · ` : ''}
              {formatDateTime(grant.decided_at)}
            </dd>
          </div>
        ) : null}
      </dl>

      {approveHint ? <div className="grant-hint">{approveHint}</div> : null}
      {actions ? <div className="grant-actions">{actions}</div> : null}

      <TechDetails testId="grant-technical-details" summary="技术详情（授权 ID / 原始引用）">
        <TechField label="授权 ID" value={grant.grant_id} copyValue={grant.grant_id} testId="grant-tech-id" />
        {grant.resources.map((r, i) => (
          <div key={`${r.type}-${r.id}-${i}`} className="tech-group">
            <TechField
              label={r.type === 'file' ? `文件 ID（资源 ${i + 1}）` : `项目 ID（资源 ${i + 1}）`}
              value={r.id}
              copyValue={r.id}
              testId={`grant-tech-resource-${i}`}
            />
            {r.type === 'file' && r.project_id && r.project_id !== r.id ? (
              <TechField
                label="所属项目 ID"
                value={r.project_id}
                copyValue={r.project_id}
                testId={`grant-tech-resource-project-${i}`}
              />
            ) : null}
          </div>
        ))}
        <TechField label="主体 ID" value={grant.subject.id} copyValue={grant.subject.id} testId="grant-tech-subject" />
      </TechDetails>
    </article>
  );
}
