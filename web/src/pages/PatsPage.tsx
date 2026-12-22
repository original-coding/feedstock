// 个人令牌管理：列表（不显示明文）、创建（明文只显示一次）、撤销、期限。
import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from '../components/Toast';
import {
  Badge,
  ConfirmDialog,
  EmptyState,
  ErrorState,
  Field,
  InlineAlert,
  Loading,
  Modal,
  OneTimeSecret,
  PageHeader,
} from '../components/ui';
import { formatDateTime } from '../lib/format';
import { describeError, fieldMessage } from '../lib/problem';
import { validateDays, validatePatName } from '../lib/validation';
import type { Pat } from '../types';

interface PatSecret {
  token: string;
  pat: Pat;
}

export function PatsPage() {
  const { api } = useAuth();
  const { notify } = useToast();
  const [pats, setPats] = useState<Pat[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [days, setDays] = useState('30');
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);
  const [nameError, setNameError] = useState<string | undefined>();
  const [daysError, setDaysError] = useState<string | undefined>();
  const [secret, setSecret] = useState<PatSecret | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<Pat | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);
  const [extendTarget, setExtendTarget] = useState<Pat | null>(null);
  const [extendDays, setExtendDays] = useState('30');
  const [extendBusy, setExtendBusy] = useState(false);
  const [extendError, setExtendError] = useState<string | null>(null);
  const [extendDaysError, setExtendDaysError] = useState<string | undefined>();

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setPats(await api.listPats());
    } catch (err) {
      setError(describeError(err));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void load();
  }, [load]);

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    setCreateError(null);
    setNameError(undefined);
    setDaysError(undefined);
    const nameErr = validatePatName(name);
    const daysNum = Number(days);
    const daysErr = validateDays(daysNum);
    if (nameErr) setNameError(nameErr);
    if (daysErr) setDaysError(daysErr);
    if (nameErr || daysErr) {
      setCreateError([nameErr, daysErr].filter(Boolean).join('；'));
      return;
    }
    setCreating(true);
    try {
      const created = await api.createPat(name.trim(), daysNum);
      setSecret({ token: created.token, pat: created.pat });
      setName('');
      setDays('30');
      notify(`个人令牌「${created.pat.name}」已创建；明文只显示一次`, 'success');
      await load();
    } catch (err) {
      setCreateError(describeError(err));
      setNameError(fieldMessage(err, 'name'));
      setDaysError(fieldMessage(err, 'expires_in_days'));
    } finally {
      setCreating(false);
    }
  };

  const dismissSecret = () => {
    // 明文只保留在本次展示中；关闭即从内存清除
    setSecret(null);
  };

  const openExtend = (pat: Pat) => {
    setExtendError(null);
    setExtendDaysError(undefined);
    setExtendDays('30');
    setExtendTarget(pat);
  };

  const closeExtend = () => {
    if (extendBusy) return;
    setExtendTarget(null);
    setExtendError(null);
    setExtendDaysError(undefined);
  };

  const submitExtend = async (event?: FormEvent) => {
    event?.preventDefault();
    if (!extendTarget) return;
    setExtendError(null);
    setExtendDaysError(undefined);
    const daysNum = Number(extendDays);
    const daysErr = validateDays(daysNum);
    if (daysErr) {
      setExtendDaysError(daysErr);
      setExtendError(daysErr);
      return;
    }
    setExtendBusy(true);
    try {
      const updated = await api.extendPat(extendTarget.pat_id, daysNum);
      notify(`个人令牌「${updated.name}」已延期至 ${formatDateTime(updated.expires_at)}`, 'success');
      setExtendTarget(null);
      await load();
    } catch (err) {
      setExtendError(describeError(err));
      setExtendDaysError(fieldMessage(err, 'extend_days'));
    } finally {
      setExtendBusy(false);
    }
  };

  const submitRevoke = async () => {
    if (!revokeTarget) return;
    setRevokeBusy(true);
    setRevokeError(null);
    try {
      await api.revokePat(revokeTarget.pat_id);
      notify(`个人令牌「${revokeTarget.name}」已撤销`, 'success');
      setRevokeTarget(null);
      await load();
    } catch (err) {
      setRevokeError(describeError(err));
    } finally {
      setRevokeBusy(false);
    }
  };

  const now = Date.now();

  return (
    <div className="page" data-testid="pats-page">
      <PageHeader
        title="个人令牌"
        description="个人令牌用于命令行和数据接入，权限与网页会话等同。明文只在创建时显示一次，服务端只保存校验值；请为不同用途创建多个命名个人令牌，并分别设置期限。未过期前可原地延期，已过期只能新建。"
        actions={
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()} data-testid="pats-refresh">
            刷新
          </button>
        }
      />

      <div className="two-col">
        <section className="card">
          <h2 className="card-title">创建个人令牌</h2>
          {createError ? (
            <InlineAlert kind="error" testId="pat-create-error">
              {createError}
            </InlineAlert>
          ) : null}
          <form className="form" onSubmit={(e) => void submitCreate(e)} noValidate data-testid="pat-create-form">
            <Field label="名称" htmlFor="pat-name" required error={nameError} hint="用于识别用途，例如 cli-ingest、ci-sync；最长 64 字符。">
              <input
                id="pat-name"
                className="input"
                type="text"
                placeholder="例如：cli-ingest"
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
                disabled={creating}
                data-testid="pat-name"
              />
            </Field>
            <Field label="有效期（天）" htmlFor="pat-days" error={daysError} hint="默认 30 天，可设置 1–3650 天；过期后自动失效。">
              <input
                id="pat-days"
                className="input input-narrow"
                type="number"
                min={1}
                max={3650}
                value={days}
                onChange={(e) => setDays(e.target.value)}
                disabled={creating}
                data-testid="pat-days"
              />
            </Field>
            <button type="submit" className="btn btn-primary" disabled={creating} data-testid="pat-create-submit">
              {creating ? '创建中…' : '创建个人令牌'}
            </button>
          </form>
          <div className="form-note">
            安全提示：个人令牌明文只显示一次，请立即保存到安全位置；不要写入代码仓库、日志或聊天记录。撤销后立即失效。
          </div>
        </section>

        <section className="card">
          <div className="card-head-row">
            <h2 className="card-title">我的个人令牌</h2>
            <span className="muted small" data-testid="pats-count">
              共 {pats.length} 个
            </span>
          </div>
          <div className="form-note">列表只展示名称、时间与使用情况，不显示明文；已撤销的个人令牌不再出现在列表中。</div>
          {loading ? <Loading label="正在加载个人令牌…" /> : null}
          {error && !loading ? (
            <ErrorState title="加载个人令牌失败" message={error} onRetry={() => void load()} testId="pats-error" />
          ) : null}
          {!loading && !error && pats.length === 0 ? (
            <EmptyState
              testId="pats-empty"
              title="还没有个人令牌"
              description="使用上方表单创建第一个个人令牌。创建后请立即保存明文；之后只能看到名称与期限。"
            />
          ) : null}
          {!loading && !error && pats.length > 0 ? (
            <div className="table-wrap">
              <table className="data-table" data-testid="pats-table">
                <thead>
                  <tr>
                    <th>名称</th>
                    <th>创建时间</th>
                    <th>到期时间</th>
                    <th>最近使用</th>
                    <th>状态</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {pats.map((pat) => {
                    const expired = Date.parse(pat.expires_at) <= now;
                    return (
                      <tr key={pat.pat_id} data-testid="pat-row" data-pat-name={pat.name}>
                        <td className="cell-strong">{pat.name}</td>
                        <td>{formatDateTime(pat.created_at)}</td>
                        <td>{formatDateTime(pat.expires_at)}</td>
                        <td>{pat.last_used_at ? formatDateTime(pat.last_used_at) : '从未使用'}</td>
                        <td>
                          <Badge tone={expired ? 'gray' : 'green'} testId="pat-status">
                            {expired ? '已过期' : '有效'}
                          </Badge>
                        </td>
                        <td>
                          <div className="row-actions">
                            {!expired ? (
                              <button
                                type="button"
                                className="btn btn-secondary btn-sm"
                                onClick={() => openExtend(pat)}
                                data-testid="pat-extend-btn"
                              >
                                延期
                              </button>
                            ) : null}
                            <button
                              type="button"
                              className="btn btn-danger-outline btn-sm"
                              onClick={() => {
                                setRevokeError(null);
                                setRevokeTarget(pat);
                              }}
                              data-testid="pat-revoke-btn"
                            >
                              撤销
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : null}
        </section>
      </div>

      {secret ? (
        <Modal
          title="个人令牌已创建"
          onClose={dismissSecret}
          size="md"
          testId="pat-secret-modal"
          footer={
            <button type="button" className="btn btn-primary" onClick={dismissSecret} data-testid="pat-secret-close">
              我已保存，关闭
            </button>
          }
        >
          <OneTimeSecret
            title="请立即保存个人令牌明文"
            value={secret.token}
            hint={`个人令牌「${secret.pat.name}」的明文只显示这一次；关闭后无法再次查看。到期时间：${formatDateTime(secret.pat.expires_at)}（${secret.pat.expires_at}）。`}
            onDismiss={dismissSecret}
            testId="pat-secret"
            hideActions
          />
        </Modal>
      ) : null}

      {extendTarget ? (
        <Modal
          title="延长个人令牌有效期"
          subtitle={`${extendTarget.name} · 当前到期：${formatDateTime(extendTarget.expires_at)}`}
          onClose={closeExtend}
          size="md"
          testId="pat-extend-dialog"
          busy={extendBusy}
          footer={
            <>
              <button type="button" className="btn btn-secondary" onClick={closeExtend} disabled={extendBusy} data-testid="pat-extend-cancel">
                取消
              </button>
              <button type="submit" form="pat-extend-form" className="btn btn-primary" disabled={extendBusy} data-testid="pat-extend-submit">
                {extendBusy ? '处理中…' : '确认延期'}
              </button>
            </>
          }
        >
          <form id="pat-extend-form" className="form" onSubmit={(e) => void submitExtend(e)} noValidate>
            {extendError ? (
              <InlineAlert kind="error" testId="pat-extend-error">
                {extendError}
              </InlineAlert>
            ) : null}
            <div className="muted small">
              仅尚未过期的个人令牌可以延期；延期只更新到期时间，token 明文保持不变。已过期令牌需要重新创建。
            </div>
            <Field label="延长天数" htmlFor="pat-extend-days" error={extendDaysError} hint="在原到期时间上增加 1–3650 天。">
              <input
                id="pat-extend-days"
                className="input input-narrow"
                type="number"
                min={1}
                max={3650}
                value={extendDays}
                onChange={(e) => setExtendDays(e.target.value)}
                disabled={extendBusy}
                data-testid="pat-extend-days"
              />
            </Field>
          </form>
        </Modal>
      ) : null}

      {revokeTarget ? (
        <ConfirmDialog
          title="确认撤销个人令牌"
          message={
            <>
              <p>
                撤销个人令牌「{revokeTarget.name}」后立即失效，使用该个人令牌的命令行或接入请求会被拒绝；已创建的授权不受影响。
              </p>
              <p className="muted small">撤销后无法恢复，只能重新创建；撤销操作会写入审计。</p>
            </>
          }
          confirmLabel="确认撤销"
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
          testId="pat-revoke-dialog"
        />
      ) : null}
    </div>
  );
}
