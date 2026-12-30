// 用户管理（仅管理员）：列表、创建（初始密码只显示一次）、启用/停用、重置密码（只显示一次）、修改显示名。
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
  TechDetails,
  TechField,
} from '../components/ui';
import { formatDateTime, isAdminUser } from '../lib/format';
import { describeError, fieldMessage } from '../lib/problem';
import { validateCreateUser } from '../lib/validation';
import type { User } from '../types';

type PendingAction =
  | { kind: 'disable'; user: User }
  | { kind: 'enable'; user: User }
  | { kind: 'reset'; user: User }
  | null;

interface SecretState {
  title: string;
  hint: string;
  value: string;
  subject: string;
}

export function UsersPage() {
  const { api, user: me, refreshUser } = useAuth();
  const { notify } = useToast();
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [createBusy, setCreateBusy] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);
  const [usernameError, setUsernameError] = useState<string | undefined>();
  const [displayNameError, setDisplayNameError] = useState<string | undefined>();

  const [editTarget, setEditTarget] = useState<User | null>(null);
  const [editDisplayName, setEditDisplayName] = useState('');
  const [editBusy, setEditBusy] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  const [pending, setPending] = useState<PendingAction>(null);
  const [pendingBusy, setPendingBusy] = useState(false);
  const [pendingError, setPendingError] = useState<string | null>(null);

  const [secret, setSecret] = useState<SecretState | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setUsers(await api.listUsers());
    } catch (err) {
      setError(describeError(err));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => {
    void load();
  }, [load]);

  const openCreate = () => {
    setNewUsername('');
    setNewDisplayName('');
    setCreateError(null);
    setUsernameError(undefined);
    setDisplayNameError(undefined);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    setCreateError(null);
    setUsernameError(undefined);
    setDisplayNameError(undefined);
    const errs = validateCreateUser({ username: newUsername, display_name: newDisplayName });
    setUsernameError(errs.username);
    setDisplayNameError(errs.display_name);
    if (errs.username || errs.display_name) return;
    setCreateBusy(true);
    try {
      const created = await api.createUser(newUsername.trim(), newDisplayName.trim());
      setCreateOpen(false);
      setSecret({
        title: '用户已创建',
        subject: `${created.user.display_name}（${created.user.username}）`,
        value: created.initial_password,
        hint: '初始密码只显示这一次；用户首次登录必须先修改密码。请通过安全渠道交付，不要写入日志或聊天记录。',
      });
      notify(`用户「${created.user.username}」已创建；初始密码只显示一次`, 'success');
      await load();
    } catch (err) {
      setCreateError(describeError(err));
      const uErr = fieldMessage(err, 'username');
      const dErr = fieldMessage(err, 'display_name');
      if (uErr) setUsernameError(uErr);
      if (dErr) setDisplayNameError(dErr);
    } finally {
      setCreateBusy(false);
    }
  };

  const openEdit = (target: User) => {
    setEditTarget(target);
    setEditDisplayName(target.display_name);
    setEditError(null);
  };

  const submitEdit = async (event: FormEvent) => {
    event.preventDefault();
    if (!editTarget) return;
    setEditError(null);
    const name = editDisplayName.trim();
    if (!name) {
      setEditError('请输入显示名');
      return;
    }
    if (name === editTarget.display_name) {
      setEditError('显示名未变化');
      return;
    }
    setEditBusy(true);
    try {
      const updated = await api.updateUser(editTarget.user_id, { display_name: name });
      notify(`已修改 ${updated.username} 的显示名`, 'success');
      setEditTarget(null);
      await load();
      if (me && updated.user_id === me.user_id) await refreshUser().catch(() => undefined);
    } catch (err) {
      setEditError(describeError(err));
    } finally {
      setEditBusy(false);
    }
  };

  const submitPending = async () => {
    if (!pending) return;
    setPendingBusy(true);
    setPendingError(null);
    try {
      if (pending.kind === 'reset') {
        const res = await api.resetUserPassword(pending.user.user_id);
        const target = pending.user;
        setPending(null);
        setSecret({
          title: '密码已重置',
          subject: `${target.display_name}（${target.username}）`,
          value: res.new_password,
          hint: '新初始密码只显示这一次；旧密码立即失效，该用户现有登录会话已被撤销，下次登录必须修改密码。请通过安全渠道交付。',
        });
        notify(`已重置 ${target.username} 的密码；新密码只显示一次`, 'success');
        await load();
      } else {
        const enable = pending.kind === 'enable';
        const updated = await api.updateUser(pending.user.user_id, { enabled: enable });
        notify(enable ? `已启用用户 ${updated.username}` : `已停用用户 ${updated.username}`, 'success');
        setPending(null);
        await load();
        if (me && updated.user_id === me.user_id) await refreshUser().catch(() => undefined);
      }
    } catch (err) {
      setPendingError(describeError(err));
    } finally {
      setPendingBusy(false);
    }
  };

  const protectedUser = (u: User) => u.username === 'admin' || (isAdminUser(u) && u.username === 'admin');

  return (
    <div className="page" data-testid="users-page">
      <PageHeader
        title="用户管理"
        description="管理员创建和停用账号，不开放自注册。初始密码与重置密码只显示一次；停用立即撤销网页会话与全部个人令牌。系统预置 admin 不可停用。"
        actions={
          <>
            <button type="button" className="btn btn-primary btn-sm" onClick={openCreate} data-testid="user-create-btn">
              + 创建用户
            </button>
            <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()} data-testid="users-refresh">
              刷新
            </button>
          </>
        }
      />

      {actionError ? (
        <InlineAlert kind="error" onClose={() => setActionError(null)}>
          {actionError}
        </InlineAlert>
      ) : null}

      {loading ? <Loading label="正在加载用户…" /> : null}
      {error && !loading ? (
        <ErrorState title="加载用户失败" message={error} onRetry={() => void load()} testId="users-error" />
      ) : null}

      {!loading && !error && users.length === 0 ? (
        <EmptyState testId="users-empty" title="暂无用户" description="点击“创建用户”添加账号。" />
      ) : null}

      {!loading && !error && users.length > 0 ? (
        <div className="card table-card">
          <div className="table-wrap">
            <table className="data-table" data-testid="users-table">
              <thead>
                <tr>
                  <th>用户名</th>
                  <th>显示名</th>
                  <th>角色</th>
                  <th>状态</th>
                  <th>创建时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {users.map((u) => {
                  const isSelf = me?.user_id === u.user_id;
                  const protectedAdmin = protectedUser(u);
                  return (
                    <tr
                      key={u.user_id}
                      data-testid="user-row"
                      data-username={u.username}
                      data-user-id={u.user_id}
                      data-enabled={String(u.enabled)}
                    >
                      <td className="cell-strong">
                        {u.username}
                        {isSelf ? <span className="muted small">（我）</span> : null}
                      </td>
                      <td>{u.display_name}</td>
                      <td>
                        {isAdminUser(u) ? <Badge tone="purple">管理员</Badge> : <Badge tone="gray">普通用户</Badge>}
                      </td>
                      <td>
                        <Badge tone={u.enabled ? 'green' : 'red'} testId="user-enabled-badge">
                          {u.enabled ? '启用' : '已停用'}
                        </Badge>
                      </td>
                      <td>{formatDateTime(u.created_at)}</td>
                      <td>
                        <div className="row-actions">
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => openEdit(u)}
                            data-testid="user-edit-btn"
                          >
                            改显示名
                          </button>
                          {protectedAdmin ? (
                            <span className="muted small" data-testid="user-protected" title="系统预置 admin 不可停用">
                              受保护
                            </span>
                          ) : (
                            <button
                              type="button"
                              className={`btn btn-sm ${u.enabled ? 'btn-danger-outline' : 'btn-secondary'}`}
                              onClick={() => {
                                setPendingError(null);
                                setPending({ kind: u.enabled ? 'disable' : 'enable', user: u });
                              }}
                              data-testid="user-toggle-btn"
                            >
                              {u.enabled ? '停用' : '启用'}
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => {
                              setPendingError(null);
                              setPending({ kind: 'reset', user: u });
                            }}
                            data-testid="user-reset-btn"
                          >
                            重置密码
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      ) : null}

      <div className="muted small">
        说明：停用用户会立即撤销其网页会话与全部个人令牌；已有资源授权保留但停止生效，重新启用后（未过期）恢复。管理员不能给自己授权；管理员查看 L2 原文需另行获得授权。
      </div>

      {createOpen ? (
        <Modal
          title="创建用户"
          subtitle="服务端生成符合密码策略的初始密码，只在创建成功后显示一次；用户首次登录必须修改。"
          onClose={() => {
            if (!createBusy) setCreateOpen(false);
          }}
          size="md"
          busy={createBusy}
          testId="create-user-modal"
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => setCreateOpen(false)}
                disabled={createBusy}
                data-testid="create-user-cancel"
              >
                取消
              </button>
              <button type="submit" form="create-user-form" className="btn btn-primary" disabled={createBusy} data-testid="create-user-submit">
                {createBusy ? '创建中…' : '创建用户'}
              </button>
            </>
          }
        >
          <form id="create-user-form" className="form" onSubmit={(e) => void submitCreate(e)} noValidate>
            {createError ? (
              <InlineAlert kind="error" testId="create-user-error">
                {createError}
              </InlineAlert>
            ) : null}
            <Field
              label="用户名"
              htmlFor="new-username"
              required
              error={usernameError}
              hint="1–64 位，仅允许字母、数字、下划线、点和连字符；创建后不可修改。"
            >
              <input
                id="new-username"
                className="input"
                type="text"
                autoComplete="off"
                placeholder="例如：alice"
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                disabled={createBusy}
                data-testid="new-username"
              />
            </Field>
            <Field label="显示名" htmlFor="new-display-name" required error={displayNameError} hint="用于界面与审计展示，可后续修改。">
              <input
                id="new-display-name"
                className="input"
                type="text"
                autoComplete="off"
                placeholder="例如：Alice 运营"
                value={newDisplayName}
                onChange={(e) => setNewDisplayName(e.target.value)}
                disabled={createBusy}
                data-testid="new-display-name"
              />
            </Field>
          </form>
        </Modal>
      ) : null}

      {editTarget ? (
        <Modal
          title="修改显示名"
          subtitle={`${editTarget.display_name}（@${editTarget.username}）`}
          onClose={() => {
            if (!editBusy) setEditTarget(null);
          }}
          size="sm"
          busy={editBusy}
          testId="edit-user-modal"
          footer={
            <>
              <button type="button" className="btn btn-secondary" onClick={() => setEditTarget(null)} disabled={editBusy} data-testid="edit-user-cancel">
                取消
              </button>
              <button type="submit" form="edit-user-form" className="btn btn-primary" disabled={editBusy} data-testid="edit-user-submit">
                {editBusy ? '保存中…' : '保存'}
              </button>
            </>
          }
        >
          <form id="edit-user-form" className="form" onSubmit={(e) => void submitEdit(e)} noValidate>
            {editError ? (
              <InlineAlert kind="error" testId="edit-user-error">
                {editError}
              </InlineAlert>
            ) : null}
            <Field label="显示名" htmlFor="edit-display-name" required>
              <input
                id="edit-display-name"
                className="input"
                type="text"
                value={editDisplayName}
                onChange={(e) => setEditDisplayName(e.target.value)}
                disabled={editBusy}
                data-testid="edit-display-name"
              />
            </Field>
            <TechDetails testId="edit-user-technical-details" summary="技术详情（用户 ID）">
              <TechField label="用户 ID" value={editTarget.user_id} copyValue={editTarget.user_id} testId="edit-user-tech-id" />
            </TechDetails>
          </form>
        </Modal>
      ) : null}

      {secret ? (
        <Modal
          title={secret.title}
          subtitle={secret.subject}
          onClose={() => setSecret(null)}
          size="md"
          testId="user-secret-modal"
          footer={
            <button type="button" className="btn btn-primary" onClick={() => setSecret(null)} data-testid="user-secret-close">
              我已保存，关闭
            </button>
          }
        >
          <OneTimeSecret
            title="请立即保存一次性密码"
            value={secret.value}
            hint={secret.hint}
            onDismiss={() => setSecret(null)}
            testId="user-secret"
            hideActions
          />
        </Modal>
      ) : null}

      {pending ? (
        <ConfirmDialog
          title={
            pending.kind === 'reset'
              ? '确认重置用户密码'
              : pending.kind === 'disable'
                ? '确认停用用户'
                : '确认启用用户'
          }
          message={
            pending.kind === 'reset' ? (
              <>
                <p>
                  重置 <strong>{pending.user.display_name}（{pending.user.username}）</strong> 的密码后：旧密码立即失效，现有网页会话被撤销，新初始密码只显示一次；用户下次登录必须修改密码。
                </p>
                <p className="muted small">该操作会写入审计；请通过安全渠道交付新密码。</p>
              </>
            ) : pending.kind === 'disable' ? (
              <>
                <p>
                  停用 <strong>{pending.user.display_name}（{pending.user.username}）</strong> 后立即生效：其网页会话与全部个人令牌立即失效，已登录页面后续请求会被拒绝；已有资源授权保留但停止生效。
                </p>
                <p className="muted small">重新启用后，未过期的授权恢复生效；停用/启用写入审计。</p>
              </>
            ) : (
              <>
                <p>
                  启用 <strong>{pending.user.display_name}（{pending.user.username}）</strong> 后，该用户可以重新登录；仍有效的资源授权恢复生效，已过期的授权不会恢复。
                </p>
                <p className="muted small">启用操作写入审计。</p>
              </>
            )
          }
          confirmLabel={pending.kind === 'reset' ? '确认重置' : pending.kind === 'disable' ? '确认停用' : '确认启用'}
          tone={pending.kind === 'enable' ? 'primary' : 'danger'}
          busy={pendingBusy}
          error={pendingError}
          onCancel={() => {
            if (!pendingBusy) {
              setPending(null);
              setPendingError(null);
            }
          }}
          onConfirm={() => void submitPending()}
          testId="user-confirm-dialog"
        />
      ) : null}
    </div>
  );
}
