// 待办：待我审批的 pending 授权（owner） + 我发起的待审批申请 + 其他与我相关的待审批记录。
// 主体与资源名称优先使用服务端按可见性补充的字段；缺失时显示占位，不显示 UUID；原始 ID 在卡片技术详情。
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from '../components/Toast';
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
import type { Grant } from '../types';

interface PendingDecision {
  grant: Grant;
  kind: 'approve' | 'reject';
}

export function TodosPage() {
  const { api, user, isAdmin } = useAuth();
  const { notify } = useToast();
  const [grants, setGrants] = useState<Grant[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [decision, setDecision] = useState<PendingDecision | null>(null);
  const [decisionReason, setDecisionReason] = useState('');
  const [decisionBusy, setDecisionBusy] = useState(false);
  const [decisionError, setDecisionError] = useState<string | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<Grant | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setGrants(await api.listGrants({ state: 'pending' }));
    } catch (err) {
      setError(describeError(err));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void load();
  }, [load]);

  const now = Date.now();

  const sections = useMemo(() => {
    const incoming: Grant[] = [];
    const mine: Grant[] = [];
    const others: Grant[] = [];
    if (!user) return { incoming, mine, others };
    for (const grant of grants) {
      const isResourceOwner = isGrantResourceOwner(grant, user.user_id);
      const subjectIsMe = grant.subject.type === 'user' && grant.subject.id === user.user_id;
      const createdByMe = grant.created_by?.user_id === user.user_id;
      if (canApproveGrant(grant, { isResourceOwner, subjectIsMe, subjectGroupIncludesMe: false })) {
        incoming.push(grant);
        continue;
      }
      if (subjectIsMe || createdByMe) {
        mine.push(grant);
        continue;
      }
      others.push(grant);
    }
    return { incoming, mine, others };
  }, [grants, user]);

  const canRevoke = useCallback(
    (grant: Grant): boolean => {
      if (!user) return false;
      const isResourceOwner = isGrantResourceOwner(grant, user.user_id);
      const subjectIsMe = grant.subject.type === 'user' && grant.subject.id === user.user_id;
      return canRevokeGrant(grants as GrantView[], grant, {
        me: user,
        isAdmin,
        isResourceOwner,
        subjectIsMe,
        projectIdOf: grantProjectIdLookup(grant),
        now,
      });
    },
    [grants, user, isAdmin, now],
  );

  const renderCard = (grant: Grant, actions: ReactNode, hint?: ReactNode) => {
    const resolved = resolveGrantResources(grant);
    const subject = subjectDisplay(grant.subject);
    return (
      <GrantCard
        key={grant.grant_id}
        grant={grant}
        resolved={resolved}
        subject={subject}
        actions={actions}
        approveHint={hint}
        testId="todo-card"
      />
    );
  };

  const submitDecision = async () => {
    if (!decision) return;
    setDecisionBusy(true);
    setDecisionError(null);
    try {
      if (decision.kind === 'approve') {
        await api.approveGrant(decision.grant.grant_id);
        notify('已批准申请，授权已生效并写入审计', 'success');
      } else {
        const reason = decisionReason.trim();
        await api.rejectGrant(decision.grant.grant_id, reason || undefined);
        notify('已拒绝该申请并写入审计', 'success');
      }
      setDecision(null);
      setDecisionReason('');
      await load();
    } catch (err) {
      setDecisionError(describeError(err));
    } finally {
      setDecisionBusy(false);
    }
  };

  const submitRevoke = async () => {
    if (!revokeTarget) return;
    setRevokeBusy(true);
    setRevokeError(null);
    try {
      await api.revokeGrant(revokeTarget.grant_id);
      notify('已撤回申请并写入审计', 'success');
      setRevokeTarget(null);
      await load();
    } catch (err) {
      setRevokeError(describeError(err));
    } finally {
      setRevokeBusy(false);
    }
  };

  const total = sections.incoming.length + sections.mine.length + sections.others.length;

  return (
    <div className="page" data-testid="todos-page">
      <PageHeader
        title="待办"
        description="资源所有者在此审批待处理的访问申请；普通用户可以查看并撤回自己发起的待审批申请。审批人不得是受益人（本人或所在组）。"
        actions={
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()} data-testid="todos-refresh">
            刷新
          </button>
        }
      />

      {loading ? <Loading label="正在加载待办…" /> : null}
      {error && !loading ? <ErrorState title="加载待办失败" message={error} onRetry={() => void load()} testId="todos-error" /> : null}

      {!loading && !error ? (
        total === 0 ? (
          <EmptyState
            testId="todos-empty"
            title="暂无待办"
            description="当前没有待你审批的访问申请，也没有你发起的待审批申请。新的申请会出现在这里；你可以在“发现”页申请访问，或在“授权”页查看全部授权。"
          />
        ) : (
          <div className="todo-sections">
            <section className="todo-section" data-testid="incoming-section">
              <div className="section-head">
                <h2>
                  待我审批 <span className="count-pill" data-testid="incoming-count">{sections.incoming.length}</span>
                </h2>
                <span className="muted small">仅资源所有者可批准/拒绝；批准后授权立即生效，有效期按申请期限计算。</span>
              </div>
              {sections.incoming.length === 0 ? (
                <div className="empty-inline" data-testid="incoming-empty">暂无待你审批的申请。</div>
              ) : (
                <div className="grant-list">
                  {sections.incoming.map((g) =>
                    renderCard(
                      g,
                      <>
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          onClick={() => {
                            setDecisionError(null);
                            setDecision({ grant: g, kind: 'approve' });
                          }}
                          data-testid="approve-btn"
                        >
                          批准
                        </button>
                        <button
                          type="button"
                          className="btn btn-danger-outline btn-sm"
                          onClick={() => {
                            setDecisionReason('');
                            setDecisionError(null);
                            setDecision({ grant: g, kind: 'reject' });
                          }}
                          data-testid="reject-btn"
                        >
                          拒绝
                        </button>
                      </>,
                      <span>你是资源所有者，可审批该申请；批准前请确认业务用途与期限。</span>,
                    ),
                  )}
                </div>
              )}
            </section>

            <section className="todo-section" data-testid="mine-section">
              <div className="section-head">
                <h2>
                  我发起的待审批申请 <span className="count-pill" data-testid="mine-count">{sections.mine.length}</span>
                </h2>
                <span className="muted small">待审批申请 7 天未处理自动过期；过期前可撤回。组授权受益人请到“授权”页查看。</span>
              </div>
              {sections.mine.length === 0 ? (
                <div className="empty-inline" data-testid="mine-empty">暂无你发起的待审批申请。</div>
              ) : (
                <div className="grant-list">
                  {sections.mine.map((g) =>
                    renderCard(
                      g,
                      canRevoke(g) ? (
                        <button
                          type="button"
                          className="btn btn-danger-outline btn-sm"
                          onClick={() => {
                            setRevokeError(null);
                            setRevokeTarget(g);
                          }}
                          data-testid="withdraw-btn"
                        >
                          撤回申请
                        </button>
                      ) : (
                        <span className="muted small">等待资源所有者审批</span>
                      ),
                      <span>等待资源所有者审批；批准后授权立即生效，待审批 7 天内有效。</span>,
                    ),
                  )}
                </div>
              )}
            </section>

            {sections.others.length > 0 ? (
              <section className="todo-section" data-testid="others-section">
                <div className="section-head">
                  <h2>
                    其他与我相关的待审批 <span className="count-pill">{sections.others.length}</span>
                  </h2>
                  <span className="muted small">你可能作为组受益人参与；如为组受益人，请联系资源所有者处理。</span>
                </div>
                <div className="grant-list">
                  {sections.others.map((g) =>
                    renderCard(
                      g,
                      canRevoke(g) ? (
                        <button
                          type="button"
                          className="btn btn-danger-outline btn-sm"
                          onClick={() => {
                            setRevokeError(null);
                            setRevokeTarget(g);
                          }}
                          data-testid="withdraw-btn"
                        >
                          撤回
                        </button>
                      ) : (
                        <span className="muted small">等待资源所有者审批</span>
                      ),
                    ),
                  )}
                </div>
              </section>
            ) : null}

            <div className="muted small">
              说明：组受益人不显示在个人待办中，可在“授权”页查看；原始 ID 与协议字段请在卡片“技术详情”中查看。
            </div>
          </div>
        )
      ) : null}

      {decision ? (
        <ConfirmDialog
          title={decision.kind === 'approve' ? '确认批准申请' : '确认拒绝申请'}
          message={
            <>
              <p>
                {decision.kind === 'approve'
                  ? '批准后授权立即生效，受益人（或组成员）将按申请动作与期限获得访问权，并写入审计。'
                  : '拒绝后该申请结束，受益人需重新发起申请；拒绝操作会写入审计。'}
              </p>
              <p className="muted small">
                资源：{resolveGrantResources(decision.grant).map((r) => r.label).join('、')}
                <br />
                动作：{grantActionLabel(decision.grant.action)} · 用途：{decision.grant.purpose}
              </p>
            </>
          }
          confirmLabel={decision.kind === 'approve' ? '确认批准' : '确认拒绝'}
          tone={decision.kind === 'reject' ? 'danger' : 'primary'}
          busy={decisionBusy}
          error={decisionError}
          onCancel={() => {
            if (!decisionBusy) {
              setDecision(null);
              setDecisionError(null);
            }
          }}
          onConfirm={() => void submitDecision()}
          testId="decision-dialog"
        >
          {decision.kind === 'reject' ? (
            <div className="field">
              <label className="field-label" htmlFor="reject-reason">
                拒绝原因（可选，写入审批记录/审计 reason）
              </label>
              <textarea
                id="reject-reason"
                className="input textarea"
                rows={2}
                maxLength={1024}
                placeholder="例如：用途说明不足，请补充使用范围后重新申请"
                value={decisionReason}
                onChange={(e) => setDecisionReason(e.target.value)}
                data-testid="reject-reason"
                disabled={decisionBusy}
              />
            </div>
          ) : null}
        </ConfirmDialog>
      ) : null}

      {revokeTarget ? (
        <ConfirmDialog
          title="确认撤回申请"
          message={
            <>
              <p>撤回后该待审批申请结束，如需访问请重新发起申请。撤回操作会写入审计。</p>
              <p className="muted small">资源：{resolveGrantResources(revokeTarget).map((r) => r.label).join('、')}</p>
            </>
          }
          confirmLabel="确认撤回"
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
          testId="withdraw-dialog"
        />
      ) : null}

      {!loading && !error ? (
        <InlineAlert kind="info" testId="todos-note">
          审批队列只展示项目/文件摘要、申请人、用途与期限；审批人不会因此获得原文访问权（管理员也不因管理员身份获得 L2 原文）。如需查看原文，请另行获得授权。
        </InlineAlert>
      ) : null}
    </div>
  );
}
