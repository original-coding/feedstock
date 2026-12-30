// 连接器管理：列表（普通用户自己的 / 管理员全部）、创建与重置凭据（明文只显示一次）、撤销、在线状态与元数据。
// 主区域以连接器名称+所有者展示；连接器 ID 收进技术详情与配置示例；创建时可填可选名称（预填默认名）。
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
import {
  connectorDisplayName,
  connectorLabel,
  formatBytes,
  formatDateTime,
  formatPercent,
} from '../lib/format';
import { describeError } from '../lib/problem';
import { validateConnectorName } from '../lib/validation';
import type { Connector, UserRef } from '../types';

type SecretState =
  | {
      kind: 'created' | 'reset';
      connectorId: string;
      credential: string;
      name?: string;
      owner?: UserRef;
    }
  | null;

type PendingAction =
  | { kind: 'reset'; connector: Connector }
  | { kind: 'revoke'; connector: Connector }
  | null;

export function ConnectorsPage() {
  const { api, user, isAdmin } = useAuth();
  const { notify } = useToast();
  const [connectors, setConnectors] = useState<Connector[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createError, setCreateError] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<SecretState>(null);
  const [revokedIds, setRevokedIds] = useState<Set<string>>(new Set());
  const [pending, setPending] = useState<PendingAction>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [actionDialogError, setActionDialogError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setConnectors(await api.listConnectors());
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
    setCreateName(user ? `${user.display_name} 的连接器` : '我的连接器');
    setCreateError(null);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    setCreateError(null);
    const name = createName.trim();
    const nameErr = validateConnectorName(name);
    if (nameErr) {
      setCreateError(nameErr);
      return;
    }
    setCreating(true);
    try {
      const created = await api.createConnector(name || undefined);
      setSecret({
        kind: 'created',
        connectorId: created.connector.connector_id,
        credential: created.credential,
        name: created.connector.name ?? name,
        owner: created.connector.owner,
      });
      setCreateOpen(false);
      notify('连接器已创建；凭据明文只显示一次，请立即保存', 'success');
      await load();
    } catch (err) {
      setCreateError(describeError(err));
    } finally {
      setCreating(false);
    }
  };

  const submitPending = async () => {
    if (!pending) return;
    setActionBusy(true);
    setActionDialogError(null);
    try {
      if (pending.kind === 'reset') {
        const res = await api.resetConnectorCredential(pending.connector.connector_id);
        setRevokedIds((prev) => {
          const next = new Set(prev);
          next.delete(pending.connector.connector_id);
          return next;
        });
        setSecret({
          kind: 'reset',
          connectorId: res.connector_id,
          credential: res.credential,
          name: pending.connector.name,
          owner: pending.connector.owner,
        });
        notify('凭据已重置；新凭据明文只显示一次，请立即保存并更新连接器配置', 'success');
        setPending(null);
        await load();
      } else {
        await api.revokeConnectorCredential(pending.connector.connector_id);
        setRevokedIds((prev) => new Set(prev).add(pending.connector.connector_id));
        notify('连接器凭据已撤销；该连接器不能再上报、提交或核销取数凭证', 'success');
        setPending(null);
        await load();
      }
    } catch (err) {
      setActionDialogError(describeError(err));
    } finally {
      setActionBusy(false);
    }
  };

  const secretConnector = secret ? connectors.find((c) => c.connector_id === secret.connectorId) : undefined;
  const secretName = secret?.name ?? secretConnector?.name;
  const secretOwner = secret?.owner ?? secretConnector?.owner;
  const secretLabel = connectorLabel(secretName, secretOwner);
  const pendingName = pending ? connectorDisplayName(pending.connector.name) : '';
  const pendingOwner = pending?.connector.owner.display_name ?? '—';
  const pendingCreatedAt = pending ? formatDateTime(pending.connector.created_at) : '—';

  return (
    <div className="page" data-testid="connectors-page">
      <PageHeader
        title="连接器"
        description={
          isAdmin
            ? '管理员可查看全部连接器的元数据与状态，并可重置或撤销任意凭据；凭据明文只在创建/重置时显示一次，管理员也不能查看已保存的明文。'
            : '管理你名下的连接器：创建连接器获取凭据（只显示一次）、重置或撤销凭据、查看在线状态与磁盘信息。普通用户只能看到自己的连接器。'
        }
        actions={
          <>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={openCreate}
              data-testid="connector-create-btn"
            >
              + 创建连接器
            </button>
            <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()} data-testid="connectors-refresh">
              刷新
            </button>
          </>
        }
      />

      {actionError ? (
        <InlineAlert kind="error" testId="connector-action-error" onClose={() => setActionError(null)}>
          {actionError}
        </InlineAlert>
      ) : null}
      <InlineAlert kind="info" testId="connector-note">
        连接器每 15 秒向中心上报状态（取数地址、版本、磁盘容量与最近心跳时间）；超过 60 秒未上报即标记为离线。连接器离线时仍可查看描述符与申请授权，但取数与接入更新会失败。
      </InlineAlert>

      {loading && connectors.length === 0 ? <Loading label="正在加载连接器…" /> : null}
      {error && !loading ? (
        <ErrorState title="加载连接器失败" message={error} onRetry={() => void load()} testId="connectors-error" />
      ) : null}

      {!loading && !error && connectors.length === 0 ? (
        <EmptyState
          testId="connectors-empty"
          title="还没有连接器"
          description="创建连接器并获取只显示一次的一次性凭据；把凭据写入连接器配置并启动后，连接器会开始上报心跳。连接器名称用于在界面中辨识，连接器 ID 会在配置示例中给出。"
          action={
            <button
              type="button"
              className="btn btn-primary"
              onClick={openCreate}
              data-testid="connectors-empty-create"
            >
              创建连接器
            </button>
          }
        />
      ) : null}

      {connectors.length > 0 ? (
        <div className="connector-list" data-testid="connector-list">
          {connectors.map((c) => {
            const isOwn = c.owner.user_id === user?.user_id;
            const canManage = isAdmin || isOwn;
            const revoked = revokedIds.has(c.connector_id);
            const diskPct = formatPercent(c.disk_used_bytes, c.disk_capacity_bytes);
            const displayName = connectorDisplayName(c.name);
            return (
              <article
                key={c.connector_id}
                className={`card connector-card ${c.online ? '' : 'connector-card-offline'}`}
                data-testid="connector-card"
                data-connector-id={c.connector_id}
                data-connector-name={displayName}
                data-online={String(c.online)}
              >
                <div className="connector-head">
                  <div className="connector-title-wrap">
                    <h2 className="connector-title" data-testid="connector-name">
                      {displayName}
                    </h2>
                    <div className="connector-badges">
                      <Badge tone={c.online ? 'green' : 'red'} testId="connector-online-badge">
                        {c.online ? '在线' : '离线'}
                      </Badge>
                      {revoked ? (
                        <Badge tone="red" testId="connector-revoked-badge">
                          凭据已撤销
                        </Badge>
                      ) : null}
                      {isOwn ? <Badge tone="blue">我的连接器</Badge> : null}
                      <Badge tone="gray">
                        所有者 {c.owner.display_name}
                        {isOwn ? '（我）' : ''}
                      </Badge>
                    </div>
                  </div>
                  {canManage ? (
                    <div className="connector-actions">
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => {
                          setActionDialogError(null);
                          setPending({ kind: 'reset', connector: c });
                        }}
                        data-testid="connector-reset-btn"
                      >
                        重置凭据
                      </button>
                      <button
                        type="button"
                        className="btn btn-danger-outline btn-sm"
                        onClick={() => {
                          setActionDialogError(null);
                          setPending({ kind: 'revoke', connector: c });
                        }}
                        disabled={revoked}
                        data-testid="connector-revoke-btn"
                      >
                        撤销凭据
                      </button>
                    </div>
                  ) : (
                    <span className="muted small">仅所有者或管理员可重置/撤销</span>
                  )}
                </div>

                <div className="detail-meta-grid connector-meta">
                  <div>
                    <span className="meta-label">在线状态</span>
                    <span className="meta-value">
                      {c.online ? '在线（最近 60 秒内有心跳）' : '离线（超过 60 秒无心跳或凭据已撤销）'}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">取数地址</span>
                    <span className="meta-value mono small" data-testid="connector-fetch-url">
                      {c.fetch_url ?? '尚未上报（启动连接器后由心跳写入）'}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">软件版本</span>
                    <span className="meta-value" data-testid="connector-version">
                      {c.software_version ?? '—'}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">最近心跳</span>
                    <span className="meta-value" data-testid="connector-last-seen">
                      {c.last_seen_at ? formatDateTime(c.last_seen_at) : '从未上报'}
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">磁盘容量 / 已用</span>
                    <span className="meta-value" data-testid="connector-disk">
                      {formatBytes(c.disk_capacity_bytes)} / {formatBytes(c.disk_used_bytes)}（{diskPct}）
                    </span>
                  </div>
                  <div>
                    <span className="meta-label">创建时间</span>
                    <span className="meta-value">{formatDateTime(c.created_at)}</span>
                  </div>
                </div>
                <TechDetails testId="connector-technical-details" summary="技术详情（连接器 ID）">
                  <TechField
                    label="连接器 ID"
                    value={c.connector_id}
                    copyValue={c.connector_id}
                    testId={`connector-tech-id-${c.connector_id}`}
                  />
                </TechDetails>
                {!c.online ? (
                  <div className="offline-note" data-testid="connector-offline-note">
                    {revoked
                      ? '凭据已撤销：连接器无法再上报、提交接入或核销取数凭证；可点击“重置凭据”生成新凭据并更新连接器配置。'
                      : '连接器离线：可查看描述符与申请授权，但取数与接入更新会失败；恢复心跳后自动恢复在线。'}
                  </div>
                ) : null}
              </article>
            );
          })}
        </div>
      ) : null}

      {createOpen ? (
        <Modal
          title="创建连接器"
          subtitle="可以给连接器起一个便于识别的名称；留空则显示为“未命名连接器”。创建成功后凭据明文只显示一次。"
          onClose={() => {
            if (!creating) {
              setCreateOpen(false);
              setCreateError(null);
            }
          }}
          size="md"
          busy={creating}
          testId="connector-create-modal"
          footer={
            <>
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => {
                  setCreateOpen(false);
                  setCreateError(null);
                }}
                disabled={creating}
                data-testid="connector-create-cancel"
              >
                取消
              </button>
              <button
                type="submit"
                form="connector-create-form"
                className="btn btn-primary"
                disabled={creating}
                data-testid="connector-create-submit"
              >
                {creating ? '创建中…' : '创建连接器'}
              </button>
            </>
          }
        >
          <form id="connector-create-form" className="form" onSubmit={(e) => void submitCreate(e)} noValidate>
            {createError ? (
              <InlineAlert kind="error" testId="connector-create-error">
                {createError}
              </InlineAlert>
            ) : null}
            <Field
              label="连接器名称（可选）"
              htmlFor="connector-name"
              hint="1–128 个字符，用于管理页、发现页与项目详情中辨识连接器；默认填入“<显示名> 的连接器”，可修改或留空。"
            >
              <input
                id="connector-name"
                className="input"
                type="text"
                maxLength={128}
                autoComplete="off"
                placeholder="例如：财务连接器"
                value={createName}
                onChange={(e) => setCreateName(e.target.value)}
                disabled={creating}
                data-testid="connector-create-name"
              />
            </Field>
            <div className="form-note">
              创建成功后中心会返回一次性凭据（只显示一次）与连接器配置示例；连接器 ID 由中心生成并写入配置示例，无需手工输入。
            </div>
          </form>
        </Modal>
      ) : null}

      {secret ? (
        <Modal
          title={secret.kind === 'created' ? '连接器已创建' : '连接器凭据已重置'}
          subtitle={`所有者：${secretOwner?.display_name ?? '—'} · 连接器：${secretLabel}`}
          onClose={() => setSecret(null)}
          size="lg"
          testId="connector-credential-modal"
          footer={
            <button type="button" className="btn btn-primary" onClick={() => setSecret(null)} data-testid="connector-secret-close">
              我已保存，关闭
            </button>
          }
        >
          <OneTimeSecret
            title="请立即保存连接器凭据"
            value={secret.credential}
            hint={
              <>
                凭据明文只显示这一次；关闭后无法再次查看（管理员也不能查看已保存的明文）。请把凭据写入连接器配置{' '}
                <code>credential</code> 字段并启动连接器；如泄露，请立即重置或撤销。
                {secret.kind === 'reset' ? ' 旧凭据已立即失效。' : ''}
              </>
            }
            onDismiss={() => setSecret(null)}
            testId="connector-secret"
            hideActions
          />
          <div className="form-note">
            连接器配置示例（技术配置，包含连接器 ID 与凭据占位，可整体复制；详见 docs/connector.md 与 docs/web.md）：
            <pre className="code-block">{`{
  "connector_id": "${secret.connectorId}",
  "credential": "<本次显示的凭据>",
  "center_url": "${window.location.origin}",
  "ca_cert_file": "/path/to/ca.crt",
  "listen_port": 9443,
  "public_fetch_origin": "https://127.0.0.1:9443",
  "external_ip": "127.0.0.1",
  "allowed_origins": ["${window.location.origin}"],
  "storage_dir": "/path/to/storage"
}`}</pre>
          </div>
        </Modal>
      ) : null}

      {pending ? (
        <ConfirmDialog
          title={pending.kind === 'reset' ? '确认重置连接器凭据' : '确认撤销连接器凭据'}
          message={
            pending.kind === 'reset' ? (
              <>
                <p>
                  重置连接器「{pendingName}」的凭据后，旧凭据立即失效；连接器需使用新凭据重启或更新配置后才能继续心跳、接入与核销取数凭证。新凭据明文只显示一次。
                </p>
                <p className="muted small">
                  所有者：{pendingOwner} · 创建于 {pendingCreatedAt} · 连接器 ID：<code>{pending.connector.connector_id}</code>。
                  重置操作会写入审计，管理员也不能查看凭据明文。
                </p>
              </>
            ) : (
              <>
                <p>
                  撤销连接器「{pendingName}」的凭据后，连接器不能再上报心跳、提交接入或核销取数凭证；该连接器将显示为离线，取数失败。
                </p>
                <p className="muted small">
                  所有者：{pendingOwner} · 创建于 {pendingCreatedAt} · 连接器 ID：<code>{pending.connector.connector_id}</code>。
                  撤销后不可恢复；如需继续使用，可重置凭据生成新凭据。撤销操作会写入审计。
                </p>
              </>
            )
          }
          confirmLabel={pending.kind === 'reset' ? '确认重置' : '确认撤销'}
          tone="danger"
          busy={actionBusy}
          error={actionDialogError}
          onCancel={() => {
            if (!actionBusy) {
              setPending(null);
              setActionDialogError(null);
            }
          }}
          onConfirm={() => void submitPending()}
          testId="connector-confirm-dialog"
        />
      ) : null}
    </div>
  );
}
