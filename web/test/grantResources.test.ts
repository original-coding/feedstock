import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  grantProjectIdLookup,
  isGrantResourceOwner,
  resolveGrantResource,
  resolveGrantResources,
} from '../src/lib/grantResources';
import type { GrantResource } from '../src/types';

const UID = '11111111-1111-1111-1111-111111111111';
const OWNER = { user_id: UID, display_name: 'Alice 运营' };
const PROJECT_ID = '22222222-2222-2222-2222-222222222222';
const FILE_ID = '33333333-3333-3333-3333-333333333333';

test('项目资源：返回项目名/所有者/密级；不可见时只显示占位且不含 UUID', () => {
  const visible = resolveGrantResource({
    type: 'project',
    id: PROJECT_ID,
    project_id: PROJECT_ID,
    project_name: '2026 年度经营分析',
    classification: 'L2',
    owner: OWNER,
  });
  assert.equal(visible.resolved, true);
  assert.equal(visible.label, '项目：2026 年度经营分析');
  assert.equal(visible.detail, '所有者 Alice 运营 · 最高密级 L2');
  assert.equal(visible.ownerId, UID);
  assert.equal(visible.projectId, PROJECT_ID);
  assert.equal(visible.label.includes(PROJECT_ID), false);

  const invisible = resolveGrantResource({ type: 'project', id: PROJECT_ID });
  assert.equal(invisible.resolved, false);
  assert.equal(invisible.label, '项目（当前不可见）');
  assert.equal(invisible.detail, '');
  assert.equal(invisible.label.includes(PROJECT_ID), false);
});

test('文件资源：返回项目名/路径/所有者/密级；缺失回退占位且不含 UUID', () => {
  const visible = resolveGrantResource({
    type: 'file',
    id: FILE_ID,
    project_id: PROJECT_ID,
    project_name: '2026 年度经营分析',
    file_path: '收入/周报.md',
    classification: 'L2',
    owner: OWNER,
  });
  assert.equal(visible.resolved, true);
  assert.equal(visible.label, '2026 年度经营分析 / 收入/周报.md');
  assert.equal(visible.detail, '所有者 Alice 运营 · 密级 L2');
  assert.equal(visible.projectId, PROJECT_ID);
  assert.equal(visible.fileId, FILE_ID);
  assert.equal(visible.path, '收入/周报.md');
  assert.equal(visible.label.includes(FILE_ID), false);

  const pathOnly = resolveGrantResource({ type: 'file', id: FILE_ID, file_path: '收入/周报.md' });
  assert.equal(pathOnly.resolved, true);
  assert.equal(pathOnly.label, '文件：收入/周报.md');

  const invisible = resolveGrantResource({ type: 'file', id: FILE_ID });
  assert.equal(invisible.resolved, false);
  assert.equal(invisible.label, '文件（当前不可见）');
  assert.equal(invisible.detail, '');
  assert.equal(invisible.label.includes(FILE_ID), false);
});

test('resolveGrantResources 批量解析保留顺序', () => {
  const resolved = resolveGrantResources({
    resources: [
      { type: 'project', id: PROJECT_ID, project_name: '经营分析' },
      { type: 'file', id: FILE_ID },
    ],
  });
  assert.deepEqual(
    resolved.map((r) => r.label),
    ['项目：经营分析', '文件（当前不可见）'],
  );
});

test('isGrantResourceOwner：全部资源 owner 为当前用户才为 true，缺失/不可见保守为 false', () => {
  const owned: GrantResource[] = [
    { type: 'project', id: PROJECT_ID, project_id: PROJECT_ID, project_name: 'A', owner: OWNER },
    { type: 'file', id: FILE_ID, project_id: PROJECT_ID, project_name: 'A', file_path: 'x.md', owner: OWNER },
  ];
  assert.equal(isGrantResourceOwner({ resources: owned }, UID), true);
  assert.equal(isGrantResourceOwner({ resources: owned }, 'u-other'), false);
  // 任一资源不可见（无 owner）时保守返回 false。
  assert.equal(
    isGrantResourceOwner({ resources: [owned[0], { type: 'file', id: FILE_ID }] }, UID),
    false,
  );
  assert.equal(isGrantResourceOwner({ resources: [] }, UID), false);
  assert.equal(isGrantResourceOwner({ resources: owned }, undefined), false);
});

test('grantProjectIdLookup：优先资源自带 project_id；缺失时项目回退自身 id、文件保守 undefined', () => {
  const grant = {
    resources: [
      { type: 'project' as const, id: PROJECT_ID, project_id: PROJECT_ID },
      { type: 'file' as const, id: FILE_ID, project_id: PROJECT_ID },
      { type: 'file' as const, id: 'file-no-project' },
    ],
  };
  const lookup = grantProjectIdLookup(grant);
  assert.equal(lookup({ type: 'project', id: PROJECT_ID }), PROJECT_ID);
  assert.equal(lookup({ type: 'file', id: FILE_ID }), PROJECT_ID);
  assert.equal(lookup({ type: 'file', id: 'file-no-project' }), undefined);
  // 不在该授权内的引用：项目可回退自身 id，文件保守 undefined。
  assert.equal(lookup({ type: 'project', id: 'other-project' }), 'other-project');
  assert.equal(lookup({ type: 'file', id: 'other-file' }), undefined);
});
