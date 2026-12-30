// 用户组：列表（任意登录用户）、创建/改名称与 owner（admin）、成员查看/加/删（admin 或组 owner）。
import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { useToast } from '../components/Toast';
import { UserCombobox } from '../components/UserCombobox';
import {
  Badge,
  ConfirmDialog,
  EmptyState,
  ErrorState,
  Field,
  InlineAlert,
  Loading,
  Modal,
  PageHeader,
  TechDetails,
  TechField,
} from '../components/ui';
import { formatDateTime } from '../lib/format';
import { describeError } from '../lib/problem';
import { userOptionLabel } from '../lib/userPicker';
import { validateGroupName } from '../lib/validation';
import type { Group, User } from '../types';

export function GroupsPage() {
  const { api, user: me, isAdmin } = useAuth();
  const { notify } = useToast();

  const [groups, setGroups] = useState<Group[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [members, setMembers] = useState<Record<string, User[]>>({});
  const [membersLoading, setMembersLoading] = useState<Record<string, boolean>>({});
  const [memberCandidates, setMemberCandidates] = useState<Record<string, User[]>>({});
  const [memberCandidatesLoading, setMemberCandidatesLoading] = useState<Record<string, boolean>>({});
  const [cardError, setCardError] = useState<{ groupId: string; message: string } | null>(null);
  const [addSelection, setAddSelection] = useState<Record<string, string>>({});
  const [addInput, setAddInput] = useState<Record<string, string>>({});
  const [addBusyId, setAddBusyId] = useState<string | null>(null);

  const [removeTarget, setRemoveTarget] = useState<{ group: Group; member: User } | null>(null);
  const [removeBusy, setRemoveBusy] = useState(false);
  const [removeError, setRemoveError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createOwnerId, setCreateOwnerId] = useState('');
  const [createBusy, setCreateBusy] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const [editTarget, setEditTarget] = useState<Group | null>(null);
  const [editName, setEditName] = useState('');
  const [editOwnerId, setEditOwnerId] = useState('');
  const [editBusy, setEditBusy] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [groupList, userList] = await Promise.all([
        api.listGroups(),
        isAdmin ? api.listUsers().catch(() => [] as User[]) : Promise.resolve([] as User[]),
      ]);
      setGroups(groupList);
      setUsers(userList);
    } catch (err) {
      setError(describeError(err));
    } finally {
      setLoading(false);
    }
  }, [api, isAdmin]);

  useEffect(() => {
    void load();
  }, [load]);

  const canManage = useCallback(
    (group: Group) => isAdmin || (!!me && group.owner.user_id === me.user_id),
    [isAdmin, me],
  );

  const loadMembers = useCallback(
    async (groupId: string) => {
      setMembersLoading((prev) => ({ ...prev, [groupId]: true }));
      try {
        const list = await api.listGroupMembers(groupId);
        setMembers((prev) => ({ ...prev, [groupId]: list }));
      } catch (err) {
        setCardError({ groupId, message: `加载成员失败：${describeError(err)}` });
      } finally {
        setMembersLoading((prev) => ({ ...prev, [groupId]: false }));
      }
    },
    [api],
  );

  const loadMemberCandidates = useCallback(
    async (groupId: string) => {
      setMemberCandidatesLoading((prev) => ({ ...prev, [groupId]: true }));
      try {
        const list = await api.listGroupMemberCandidates(groupId);
        setMemberCandidates((prev) => ({ ...prev, [groupId]: list }));
      } catch (err) {
        setCardError({ groupId, message: `加载候选用户失败：${describeError(err)}` });
      } finally {
        setMemberCandidatesLoading((prev) => ({ ...prev, [groupId]: false }));
      }
    },
    [api],
  );

  const toggleGroup = (group: Group) => {
    setCardError(null);
    const isOpen = expanded.has(group.group_id);
    if (isOpen) {
      setExpanded((prev) => {
        const next = new Set(prev);
        next.delete(group.group_id);
        return next;
      });
      return;
    }
    setExpanded((prev) => new Set(prev).add(group.group_id));
    if (canManage(group)) {
      void loadMembers(group.group_id);
      void loadMemberCandidates(group.group_id);
    }
  };

  const submitAddMember = async (group: Group) => {
    const groupId = group.group_id;
    setCardError(null);
    const userId = addSelection[groupId] ?? '';
    if (!userId) {
      setCardError({ groupId, message: '请从候选下拉列表选择要添加的用户' });
      return;
    }
    setAddBusyId(groupId);
    try {
      await api.addGroupMember(groupId, userId);
      notify('已添加组成员', 'success');
      setAddSelection((prev) => ({ ...prev, [groupId]: '' }));
      setAddInput((prev) => ({ ...prev, [groupId]: '' }));
      await Promise.all([loadMembers(groupId), loadMemberCandidates(groupId)]);
    } catch (err) {
      setCardError({ groupId, message: `添加成员失败：${describeError(err)}` });
    } finally {
      setAddBusyId(null);
    }
  };

  const submitRemoveMember = async () => {
    if (!removeTarget) return;
    setRemoveBusy(true);
    setRemoveError(null);
    try {
      await api.removeGroupMember(removeTarget.group.group_id, removeTarget.member.user_id);
      notify(`已将 ${removeTarget.member.display_name} 移出「${removeTarget.group.name}」`, 'success');
      const groupId = removeTarget.group.group_id;
      setRemoveTarget(null);
      await Promise.all([loadMembers(groupId), loadMemberCandidates(groupId)]);
    } catch (err) {
      setRemoveError(describeError(err));
    } finally {
      setRemoveBusy(false);
    }
  };

  const openCreate = () => {
    setCreateName('');
    setCreateOwnerId(me?.user_id ?? '');
    setCreateError(null);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    setCreateError(null);
    const nameErr = validateGroupName(createName);
    if (nameErr) {
      setCreateError(nameErr);
      return;
    }
    if (!createOwnerId) {
      setCreateError('请选择组负责人');
      return;
    }
    setCreateBusy(true);
    try {
      const created = await api.createGroup(createName.trim(), createOwnerId);
      setCreateOpen(false);
      notify(`用户组「${created.name}」已创建`, 'success');
      await load();
      setExpanded((prev) => new Set(prev).add(created.group_id));
      await Promise.all([loadMembers(created.group_id), loadMemberCandidates(created.group_id)]);
    } catch (err) {
      setCreateError(describeError(err));
    } finally {
      setCreateBusy(false);
    }
  };

  const openEdit = (group: Group) => {
    setEditTarget(group);
    setEditName(group.name);
    setEditOwnerId(group.owner.user_id);
    setEditError(null);
  };

  const submitEdit = async (event: FormEvent) => {
    event.preventDefault();
    if (!editTarget) return;
    setEditError(null);
    const nextName = editName.trim();
    const nameErr = validateGroupName(nextName);
    if (nameErr) {
      setEditError(nameErr);
      return;
    }
    const patch: { name?: string; owner_id?: string } = {};
    if (nextName !== editTarget.name) patch.name = nextName;
    if (editOwnerId && editOwnerId !== editTarget.owner.user_id) patch.owner_id = editOwnerId;
    if (Object.keys(patch).length === 0) {
      setEditError('未检测到修改');
      return;
    }
    setEditBusy(true);
    try {
      await api.updateGroup(editTarget.group_id, patch);
      notify('用户组已更新', 'success');
      setEditTarget(null);
      await load();
    } catch (err) {
      setEditError(describeError(err));
    } finally {
      setEditBusy(false);
    }
  };

  return (
    <div className="page" data-testid="groups-page">
      <PageHeader
        title="用户组"
        description="每个用户组有一名负责人管理成员；管理员可创建用户组、修改名称与负责人。组授权对当前和未来成员动态生效，离组立即失效；负责人身份不自动带来资源访问权。"
        actions={
          <>
            {isAdmin ? (
              <button type="button" className="btn btn-primary btn-sm" onClick={openCreate} data-testid="group-create-btn">
                + 创建用户组
              </button>
            ) : null}
            <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()} data-testid="groups-refresh">
              刷新
            </button>
          </>
        }
      />

      {!isAdmin ? (
        <InlineAlert kind="info" testId="groups-nonadmin-note">
          用户组列表对所有登录用户可见，便于申请/授权时选择组；只有管理员可以创建/修改用户组，成员查看与增删仅管理员或该组负责人可操作。
        </InlineAlert>
      ) : null}

      {loading ? <Loading label="正在加载用户组…" /> : null}
      {error && !loading ? (
        <ErrorState title="加载用户组失败" message={error} onRetry={() => void load()} testId="groups-error" />
      ) : null}

      {!loading && !error && groups.length === 0 ? (
        <EmptyState
          testId="groups-empty"
          title="暂无用户组"
          description={isAdmin ? '点击“创建用户组”创建第一个用户组并指定组负责人。' : '管理员尚未创建用户组。组授权需要先创建用户组。'}
          action={
            isAdmin ? (
              <button type="button" className="btn btn-primary" onClick={openCreate} data-testid="groups-empty-create">
                创建用户组
              </button>
            ) : undefined
          }
        />
      ) : null}

      {!loading && !error && groups.length > 0 ? (
        <div className="group-list" data-testid="group-list">
          {groups.map((group) => {
            const open = expanded.has(group.group_id);
            const manageable = canManage(group);
            const isOwner = !!me && group.owner.user_id === me.user_id;
            const groupMembers = members[group.group_id];
            const loadingMembers = !!membersLoading[group.group_id];
            const groupCandidates = memberCandidates[group.group_id];
            const loadingCandidates = !!memberCandidatesLoading[group.group_id];
            const cardErr = cardError?.groupId === group.group_id ? cardError.message : null;
            return (
              <article key={group.group_id} className="card group-card" data-testid="group-card" data-group-id={group.group_id}>
                <div className="group-head">
                  <div>
                    <h2 className="group-name" data-testid="group-name">
                      {group.name}
                    </h2>
                    <div className="group-badges">
                      <Badge tone="blue" testId="group-owner-badge">
                        负责人：{group.owner.display_name}
                        {isOwner ? '（我）' : ''}
                      </Badge>
                      {isOwner ? <Badge tone="green">我是负责人</Badge> : null}
                      <span className="muted small">创建于 {formatDateTime(group.created_at)}</span>
                    </div>
                  </div>
                  <div className="group-actions">
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => toggleGroup(group)}
                      data-testid="group-members-btn"
                      aria-expanded={open}
                    >
                      {open ? '收起成员' : '查看成员'}
                    </button>
                    {isAdmin ? (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => openEdit(group)}
                        data-testid="group-edit-btn"
                      >
                        编辑
                      </button>
                    ) : null}
                  </div>
                </div>

                <TechDetails testId="group-technical-details" summary="技术详情（组 ID）">
                  <TechField label="组 ID" value={group.group_id} copyValue={group.group_id} testId="group-tech-id" />
                </TechDetails>

                {open ? (
                  <div className="group-members" data-testid="group-members">
                    {cardErr ? (
                      <InlineAlert kind="error" testId="group-card-error">
                        {cardErr}
                      </InlineAlert>
                    ) : null}
                    {!manageable ? (
                      <div className="muted small" data-testid="group-members-restricted">
                        成员列表仅管理员或组负责人可查看；你可以查看组名与负责人，并在授权时选择该组。
                      </div>
                    ) : loadingMembers && !groupMembers ? (
                      <Loading label="正在加载成员…" />
                    ) : (
                      <>
                        {(groupMembers ?? []).length === 0 ? (
                          <div className="empty-inline" data-testid="group-members-empty">
                            该组暂无成员。从下方输入姓名或用户名搜索并添加成员（也可粘贴用户 ID）。
                          </div>
                        ) : (
                          <div className="member-list" data-testid="group-member-list">
                            {(groupMembers ?? []).map((member) => (
                              <div
                                className="member-row"
                                key={member.user_id}
                                data-testid="group-member-row"
                                data-user-id={member.user_id}
                                title={`用户 ID：${member.user_id}`}
                              >
                                <span className="member-name">
                                  {member.display_name} <span className="muted small">@{member.username}</span>
                                </span>
                                {group.owner.user_id === member.user_id ? <Badge tone="blue">负责人</Badge> : null}
                                {!member.enabled ? <Badge tone="red">已停用</Badge> : null}
                                <button
                                  type="button"
                                  className="btn btn-danger-outline btn-sm"
                                  onClick={() => {
                                    setRemoveError(null);
                                    setRemoveTarget({ group, member });
                                  }}
                                  data-testid="group-member-remove-btn"
                                >
                                  移除
                                </button>
                              </div>
                            ))}
                          </div>
                        )}

                        <div className="member-add">
                          <UserCombobox
                            users={groupCandidates ?? []}
                            value={addSelection[group.group_id] ?? ''}
                            inputValue={addInput[group.group_id] ?? ''}
                            onInputChange={(text) => {
                              setAddInput((prev) => ({ ...prev, [group.group_id]: text }));
                              setAddSelection((prev) => ({ ...prev, [group.group_id]: '' }));
                            }}
                            onSelect={(u) => {
                              setAddSelection((prev) => ({ ...prev, [group.group_id]: u.user_id }));
                              setAddInput((prev) => ({ ...prev, [group.group_id]: userOptionLabel(u) }));
                            }}
                            loading={loadingCandidates}
                            disabled={!groupCandidates || groupCandidates.length === 0}
                            placeholder={groupCandidates && groupCandidates.length === 0 ? '暂无可添加用户' : '输入姓名或用户名搜索（支持粘贴用户 ID）'}
                            ariaLabel="搜索要添加的组成员"
                            inputTestId="group-add-input"
                            dropdownTestId="group-add-dropdown"
                            optionTestId="group-add-option"
                            noMatchTestId="group-add-no-match"
                            emptyTestId="group-add-empty"
                          />
                          <button
                            type="button"
                            className="btn btn-primary btn-sm"
                            onClick={() => void submitAddMember(group)}
                            disabled={addBusyId === group.group_id || !(addSelection[group.group_id] ?? '')}
                            data-testid="group-add-member-btn"
                          >
                            {addBusyId === group.group_id ? '添加中…' : '添加成员'}
                          </button>
                          {loadingCandidates ? <span className="muted small">正在加载候选用户…</span> : null}
                          {groupCandidates && groupCandidates.length === 0 ? (
                            <span className="muted small" data-testid="group-add-empty-note">
                              所有启用用户已在组内或没有可添加用户
                            </span>
                          ) : null}
                          {!loadingCandidates && groupCandidates && groupCandidates.length > 0 ? (
                            <span className="muted small">支持按姓名或用户名搜索（也可粘贴用户 ID）；输入无匹配时显示全部可添加用户。</span>
                          ) : null}
                        </div>
                      </>
                    )}
                  </div>
                ) : null}
              </article>
            );
          })}
        </div>
      ) : null}

      <div className="muted small">
        说明：组负责人不自动成为成员，也不自动获得资源访问权；给组授权后，当前与未来成员动态获得权限，离组立即失效。成员管理操作写入审计。
      </div>

      {createOpen ? (
        <Modal
          title="创建用户组"
          subtitle="仅管理员可创建；创建时指定组负责人（负责管理成员）。"
          onClose={() => {
            if (!createBusy) setCreateOpen(false);
          }}
          size="md"
          busy={createBusy}
          testId="create-group-modal"
          footer={
            <>
              <button type="button" className="btn btn-secondary" onClick={() => setCreateOpen(false)} disabled={createBusy} data-testid="create-group-cancel">
                取消
              </button>
              <button type="submit" form="create-group-form" className="btn btn-primary" disabled={createBusy} data-testid="create-group-submit">
                {createBusy ? '创建中…' : '创建用户组'}
              </button>
            </>
          }
        >
          <form id="create-group-form" className="form" onSubmit={(e) => void submitCreate(e)} noValidate>
            {createError ? (
              <InlineAlert kind="error" testId="create-group-error">
                {createError}
              </InlineAlert>
            ) : null}
            <Field label="组名" htmlFor="new-group-name" required hint="1–128 个字符，例如：运营组。">
              <input
                id="new-group-name"
                className="input"
                type="text"
                placeholder="例如：运营组"
                value={createName}
                onChange={(e) => setCreateName(e.target.value)}
                disabled={createBusy}
                data-testid="new-group-name"
              />
            </Field>
            <Field label="组负责人" htmlFor="new-group-owner" required hint="负责人可管理成员（加/删）；管理员也可管理成员与修改组信息。">
              <select
                id="new-group-owner"
                className="input"
                value={createOwnerId}
                onChange={(e) => setCreateOwnerId(e.target.value)}
                disabled={createBusy}
                data-testid="new-group-owner"
              >
                <option value="">请选择负责人…</option>
                {users.map((u) => (
                  <option key={u.user_id} value={u.user_id} disabled={!u.enabled}>
                    {u.display_name}（{u.username}）{u.enabled ? '' : '（已停用）'}
                  </option>
                ))}
              </select>
            </Field>
          </form>
        </Modal>
      ) : null}

      {editTarget ? (
        <Modal
          title="编辑用户组"
          subtitle={`${editTarget.name} · 负责人：${editTarget.owner.display_name}`}
          onClose={() => {
            if (!editBusy) setEditTarget(null);
          }}
          size="md"
          busy={editBusy}
          testId="edit-group-modal"
          footer={
            <>
              <button type="button" className="btn btn-secondary" onClick={() => setEditTarget(null)} disabled={editBusy} data-testid="edit-group-cancel">
                取消
              </button>
              <button type="submit" form="edit-group-form" className="btn btn-primary" disabled={editBusy} data-testid="edit-group-submit">
                {editBusy ? '保存中…' : '保存'}
              </button>
            </>
          }
        >
          <form id="edit-group-form" className="form" onSubmit={(e) => void submitEdit(e)} noValidate>
            {editError ? (
              <InlineAlert kind="error" testId="edit-group-error">
                {editError}
              </InlineAlert>
            ) : null}
            <Field label="组名" htmlFor="edit-group-name" required>
              <input
                id="edit-group-name"
                className="input"
                type="text"
                value={editName}
                onChange={(e) => setEditName(e.target.value)}
                disabled={editBusy}
                data-testid="edit-group-name"
              />
            </Field>
            <Field label="组负责人" htmlFor="edit-group-owner" hint="变更负责人后，原负责人失去成员管理权限，新负责人获得。">
              <select
                id="edit-group-owner"
                className="input"
                value={editOwnerId}
                onChange={(e) => setEditOwnerId(e.target.value)}
                disabled={editBusy}
                data-testid="edit-group-owner"
              >
                {users.map((u) => (
                  <option key={u.user_id} value={u.user_id} disabled={!u.enabled}>
                    {u.display_name}（{u.username}）{u.enabled ? '' : '（已停用）'}
                  </option>
                ))}
              </select>
            </Field>
            <TechDetails testId="edit-group-technical-details" summary="技术详情（组 ID）">
              <TechField label="组 ID" value={editTarget.group_id} copyValue={editTarget.group_id} testId="edit-group-tech-id" />
            </TechDetails>
          </form>
        </Modal>
      ) : null}

      {removeTarget ? (
        <ConfirmDialog
          title="确认移除组成员"
          message={
            <>
              <p>
                将 <strong>{removeTarget.member.display_name}（{removeTarget.member.username}）</strong> 移出用户组「{removeTarget.group.name}」。
              </p>
              <p className="muted small">移除后立即生效：该成员通过该组获得的授权访问权立即失效（个人授权与其他组授权不受影响）。移除操作写入审计。</p>
            </>
          }
          confirmLabel="确认移除"
          tone="danger"
          busy={removeBusy}
          error={removeError}
          onCancel={() => {
            if (!removeBusy) {
              setRemoveTarget(null);
              setRemoveError(null);
            }
          }}
          onConfirm={() => void submitRemoveMember()}
          testId="group-remove-dialog"
        />
      ) : null}
    </div>
  );
}
