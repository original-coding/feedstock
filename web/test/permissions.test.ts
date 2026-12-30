import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  canApproveGrant,
  canEditFile,
  canManageGrantsForResource,
  canEditProject,
  canGrantResources,
  canRevokeGrant,
  hasActiveManageGrant,
  isActiveGrant,
  validateGrantSelection,
  type GrantView,
  type ResourceRef,
} from '../src/lib/permissions';

const NOW = Date.parse('2026-12-15T12:00:00Z');
const PROJECT_ID = 'p1';
const OTHER_PROJECT_ID = 'p2';
const FILE_ID = 'f1';
const OTHER_FILE_ID = 'f2';

function grant(overrides: Partial<GrantView> = {}): GrantView {
  return {
    grant_id: 'g1',
    action: 'manage_grants',
    state: 'active',
    resources: [{ type: 'project', id: PROJECT_ID }],
    subject: { type: 'user', id: 'u-bob' },
    expires_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

const alice = { user_id: 'u-alice', username: 'alice', is_admin: false };
const admin = { user_id: 'u-admin', username: 'admin', is_admin: true };
const bob = { user_id: 'u-bob', username: 'bob', is_admin: false };

test('isActiveGrant：仅 active 且未过期算有效', () => {
  assert.equal(isActiveGrant(grant(), NOW), true);
  assert.equal(isActiveGrant(grant({ state: 'pending' }), NOW), false);
  assert.equal(isActiveGrant(grant({ state: 'revoked' }), NOW), false);
  assert.equal(isActiveGrant(grant({ expires_at: '2026-12-15T11:59:59Z' }), NOW), false);
  assert.equal(isActiveGrant(grant({ expires_at: undefined }), NOW), true);
});

test('hasActiveManageGrant：项目资源只被项目级 manage_grants 覆盖；文件可被项目级或文件级覆盖', () => {
  const projectLevel = [grant()];
  const fileLevel = [grant({ resources: [{ type: 'file', id: FILE_ID }] })];
  const pending = [grant({ state: 'pending' })];
  assert.equal(hasActiveManageGrant(projectLevel, { type: 'project', id: PROJECT_ID }, PROJECT_ID, NOW), true);
  assert.equal(hasActiveManageGrant(projectLevel, { type: 'file', id: FILE_ID }, PROJECT_ID, NOW), true);
  assert.equal(hasActiveManageGrant(fileLevel, { type: 'file', id: FILE_ID }, PROJECT_ID, NOW), true);
  assert.equal(hasActiveManageGrant(fileLevel, { type: 'project', id: PROJECT_ID }, PROJECT_ID, NOW), false);
  assert.equal(hasActiveManageGrant(fileLevel, { type: 'file', id: OTHER_FILE_ID }, PROJECT_ID, NOW), false);
  assert.equal(hasActiveManageGrant(projectLevel, { type: 'project', id: OTHER_PROJECT_ID }, OTHER_PROJECT_ID, NOW), false);
  assert.equal(hasActiveManageGrant(pending, { type: 'project', id: PROJECT_ID }, PROJECT_ID, NOW), false);
  // 待审批/已撤销的 manage_grants 不授权管理
  assert.equal(hasActiveManageGrant([grant({ state: 'expired' })], { type: 'project', id: PROJECT_ID }, PROJECT_ID, NOW), false);
});

test('canEditProject：owner/admin 可改摘要/标签/discoverability；项目级管理权只能改摘要/标签', () => {
  const project = { project_id: PROJECT_ID, owner: { user_id: alice.user_id } };
  assert.deepEqual(canEditProject([], admin, project, NOW), { summaryTags: true, discoverability: true });
  assert.deepEqual(canEditProject([], alice, project, NOW), { summaryTags: true, discoverability: true });
  assert.deepEqual(canEditProject([], bob, project, NOW), { summaryTags: false, discoverability: false });
  const managerGrants = [grant({ subject: { type: 'user', id: bob.user_id } })];
  assert.deepEqual(canEditProject(managerGrants, bob, project, NOW), { summaryTags: true, discoverability: false });
  // 文件级管理权不能改项目
  const fileManager = [grant({ resources: [{ type: 'file', id: FILE_ID }], subject: { type: 'user', id: bob.user_id } })];
  assert.deepEqual(canEditProject(fileManager, bob, project, NOW), { summaryTags: false, discoverability: false });
  // 待审批管理权无效
  const pendingManager = [grant({ state: 'pending', subject: { type: 'user', id: bob.user_id } })];
  assert.deepEqual(canEditProject(pendingManager, bob, project, NOW), { summaryTags: false, discoverability: false });
});

test('文件级 manage_grants 仍可管理该文件授权，但不能改文件摘要', () => {
  const project = { project_id: PROJECT_ID, owner: { user_id: alice.user_id } };
  const fileGrant = grant({ resources: [{ type: 'file', id: FILE_ID }], subject: { type: 'user', id: bob.user_id } });
  assert.equal(canManageGrantsForResource([fileGrant], bob, project, { type: 'file', id: FILE_ID }, NOW), true);
  assert.deepEqual(canEditFile([fileGrant], bob, project, { file_id: FILE_ID, classification: 'L2' }, NOW), {
    summaryTags: false,
    discoverability: false,
  });
});

test('canEditFile：owner/admin 全量；仅项目级管理权可改摘要（文件级管理权不可改文件摘要）', () => {
  const project = { project_id: PROJECT_ID, owner: { user_id: alice.user_id } };
  const file = { file_id: FILE_ID, classification: 'L2' as const };
  assert.deepEqual(canEditFile([], admin, project, file, NOW), { summaryTags: true, discoverability: true });
  assert.deepEqual(canEditFile([], alice, project, file, NOW), { summaryTags: true, discoverability: true });
  assert.deepEqual(canEditFile([], bob, project, file, NOW), { summaryTags: false, discoverability: false });
  const projectManager = [grant({ subject: { type: 'user', id: bob.user_id } })];
  assert.deepEqual(canEditFile(projectManager, bob, project, file, NOW), { summaryTags: true, discoverability: false });
  // 文件级 manage_grants 只能管理该文件授权，不能修改文件摘要。
  const fileManager = [
    grant({ resources: [{ type: 'file', id: FILE_ID }], subject: { type: 'user', id: bob.user_id } }),
  ];
  assert.deepEqual(canEditFile(fileManager, bob, project, file, NOW), { summaryTags: false, discoverability: false });
  const otherFileManager = [
    grant({ resources: [{ type: 'file', id: OTHER_FILE_ID }], subject: { type: 'user', id: bob.user_id } }),
  ];
  assert.deepEqual(canEditFile(otherFileManager, bob, project, file, NOW), { summaryTags: false, discoverability: false });
});

test('canRevokeGrant：admin/owner/受益人/有效管理者可撤销普通授权；管理权仅 admin/owner/受益人可撤销', () => {
  const projectRef: ResourceRef = { type: 'project', id: PROJECT_ID };
  const base = {
    me: bob,
    isAdmin: false,
    isResourceOwner: false,
    subjectIsMe: false,
    projectIdOf: () => PROJECT_ID,
    now: NOW,
  };
  const normalGrant = grant({ action: 'fetch_raw', subject: { type: 'user', id: 'u-bob' } });
  // admin 任意
  assert.equal(canRevokeGrant([], normalGrant, { ...base, me: admin, isAdmin: true }), true);
  // owner 任意
  assert.equal(canRevokeGrant([], normalGrant, { ...base, me: alice, isResourceOwner: true }), true);
  // 受益人本人
  assert.equal(canRevokeGrant([], normalGrant, { ...base, subjectIsMe: true }), true);
  // 普通用户/无关人
  assert.equal(canRevokeGrant([], normalGrant, base), false);
  // 有效 manage_grants 持有者可撤销普通授权
  const manager = [grant({ subject: { type: 'user', id: bob.user_id } })];
  assert.equal(canRevokeGrant(manager, normalGrant, base), true);
  // 管理者不能撤销他人的 manage_grants
  const mgGrant = grant({ action: 'manage_grants', subject: { type: 'user', id: 'u-charlie' } });
  assert.equal(canRevokeGrant(manager, mgGrant, base), false);
  // 受益人本人可放弃 manage_grants
  assert.equal(canRevokeGrant([], mgGrant, { ...base, subjectIsMe: true }), true);
  // 文件资源经 projectIdOf 解析后，项目级管理权可撤销该文件授权
  const fileGrant = grant({ action: 'view', resources: [{ type: 'file', id: FILE_ID }] });
  assert.equal(canRevokeGrant(manager, fileGrant, base), true);
  // 管理权不覆盖其他项目
  assert.equal(canRevokeGrant(manager, fileGrant, { ...base, projectIdOf: () => OTHER_PROJECT_ID }), false);
  // 不知归属资源时保守拒绝
  assert.equal(canRevokeGrant(manager, fileGrant, { ...base, projectIdOf: () => undefined }), false);
  // pending 的普通授权：管理者也可撤销（创建者/管理者）
  const pendingGrant = grant({ action: 'fetch_raw', state: 'pending', resources: [projectRef] });
  assert.equal(canRevokeGrant(manager, pendingGrant, base), true);
});

test('canApproveGrant：仅资源 owner 可审批，且审批人不能是受益人', () => {
  const g = grant({ action: 'fetch_raw', state: 'pending', subject: { type: 'user', id: bob.user_id } });
  assert.equal(canApproveGrant(g, { isResourceOwner: true, subjectIsMe: false, subjectGroupIncludesMe: false }), true);
  assert.equal(canApproveGrant(g, { isResourceOwner: false, subjectIsMe: false, subjectGroupIncludesMe: false }), false);
  assert.equal(canApproveGrant(g, { isResourceOwner: true, subjectIsMe: true, subjectGroupIncludesMe: false }), false);
  assert.equal(canApproveGrant(g, { isResourceOwner: true, subjectIsMe: false, subjectGroupIncludesMe: true }), true);
  assert.equal(
    canApproveGrant(grant({ state: 'active' }), { isResourceOwner: true, subjectIsMe: false, subjectGroupIncludesMe: false }),
    false,
  );
  // 组受益人：非组内成员的 owner 可以审批
  const groupGrant = grant({ state: 'pending', subject: { type: 'group', id: 'g1' } });
  assert.equal(
    canApproveGrant(groupGrant, { isResourceOwner: true, subjectIsMe: false, subjectGroupIncludesMe: false }),
    true,
  );
});

test('canGrantResources：owner/admin/覆盖全部资源的有效 manage_grants 才能主动授权', () => {
  const resProject = { ref: { type: 'project', id: PROJECT_ID } as ResourceRef, projectId: PROJECT_ID, ownerId: alice.user_id };
  const resFile = { ref: { type: 'file', id: FILE_ID } as ResourceRef, projectId: PROJECT_ID, ownerId: alice.user_id };
  const resOtherOwner = {
    ref: { type: 'project', id: OTHER_PROJECT_ID } as ResourceRef,
    projectId: OTHER_PROJECT_ID,
    ownerId: 'u-other',
  };
  assert.equal(canGrantResources([], admin, [resProject, resOtherOwner], NOW), true);
  assert.equal(canGrantResources([], alice, [resProject, resFile], NOW), true);
  assert.equal(canGrantResources([], alice, [resProject, resOtherOwner], NOW), false);
  assert.equal(canGrantResources([], bob, [resProject], NOW), false);
  const projectManager = [grant({ subject: { type: 'user', id: bob.user_id } })];
  assert.equal(canGrantResources(projectManager, bob, [resProject, resFile], NOW), true);
  // 文件级管理权不能覆盖项目资源
  const fileManager = [
    grant({ resources: [{ type: 'file', id: FILE_ID }], subject: { type: 'user', id: bob.user_id } }),
  ];
  assert.equal(canGrantResources(fileManager, bob, [resFile], NOW), true);
  assert.equal(canGrantResources(fileManager, bob, [resProject], NOW), false);
  // 待审批管理权不算
  const pendingManager = [grant({ state: 'pending', subject: { type: 'user', id: bob.user_id } })];
  assert.equal(canGrantResources(pendingManager, bob, [resProject], NOW), false);
  // 空资源集不自动通过
  assert.equal(canGrantResources([], alice, [], NOW), false);
});

test('validateGrantSelection：批量同密级、fetch_raw 仅 L2、空选择', () => {
  assert.match(validateGrantSelection([], 'view') ?? '', /至少选择一个资源/);
  assert.equal(validateGrantSelection([{ classification: 'L2' }, { classification: 'L2' }], 'fetch_raw'), null);
  assert.equal(validateGrantSelection([{ classification: 'L1' }, { classification: 'L1' }], 'view'), null);
  assert.match(validateGrantSelection([{ classification: 'L1' }, { classification: 'L2' }], 'fetch_raw') ?? '', /同一密级/);
  assert.match(validateGrantSelection([{ classification: 'L1' }, { classification: 'L2' }], 'view') ?? '', /同一密级/);
  assert.match(validateGrantSelection([{ classification: 'L1' }], 'fetch_raw') ?? '', /仅适用于 L2/);
  // manage_grants 不受批量同密级/仅 L2 限制
  assert.equal(validateGrantSelection([{ classification: 'L1' }, { classification: 'L2' }], 'manage_grants'), null);
  // 单文件 L2
  assert.equal(validateGrantSelection([{ classification: 'L2' }], 'view'), null);
});

test('canRevokeGrant：created_by 发起人可撤回自己发起的授权（含 manage_grants）；缺失时保守回退', () => {
  const base = {
    me: bob,
    isAdmin: false,
    isResourceOwner: false,
    subjectIsMe: false,
    projectIdOf: () => PROJECT_ID,
    now: NOW,
  };
  // bob 发起、受益人为他人（例如资源管理者发起普通授权）：创建者可撤回。
  const createdByBob = grant({
    action: 'fetch_raw',
    state: 'pending',
    subject: { type: 'user', id: 'u-charlie' },
    created_by: { user_id: bob.user_id, display_name: 'Bob' },
  });
  assert.equal(canRevokeGrant([], createdByBob, base), true);
  // 其他普通用户（非创建者/非受益人/非管理者）不可撤回。
  assert.equal(
    canRevokeGrant([], createdByBob, { ...base, me: { user_id: 'u-dave', username: 'dave', is_admin: false } }),
    false,
  );
  // 自己发起的 manage_grants 可撤回；其他管理者不能撤销他人的 manage_grants。
  const ownManage = grant({
    action: 'manage_grants',
    state: 'active',
    subject: { type: 'user', id: 'u-charlie' },
    created_by: { user_id: bob.user_id, display_name: 'Bob' },
  });
  assert.equal(canRevokeGrant([], ownManage, base), true);
  const otherManage = grant({
    action: 'manage_grants',
    state: 'active',
    subject: { type: 'user', id: 'u-charlie' },
    created_by: { user_id: alice.user_id, display_name: 'Alice' },
  });
  const manager = [grant({ subject: { type: 'user', id: bob.user_id } })];
  assert.equal(canRevokeGrant(manager, otherManage, base), false);
  // 发起人本人（alice）仍可撤回自己发起的 manage_grants。
  assert.equal(canRevokeGrant(manager, otherManage, { ...base, me: alice }), true);
  // created_by 缺失时维持原有行为：无关用户不可撤回。
  const noCreator = grant({ action: 'fetch_raw', state: 'pending', subject: { type: 'user', id: 'u-charlie' } });
  assert.equal(canRevokeGrant([], noCreator, base), false);
});
