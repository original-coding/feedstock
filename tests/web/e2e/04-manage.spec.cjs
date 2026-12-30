'use strict';
// 04 管理：连接器→项目→文件树（折叠/展开）、详情、编辑摘要/标签/discoverability、
// 删除项目仅 owner/admin（只清中心目录与索引）；manage_grants 委托管理权限边界（owner/admin 可改 discoverability，管理者只能改摘要/标签）。
const { test, expect } = require('@playwright/test');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let alice;
let bob;
let p1;
let p4;
let weeklyReport;

test.beforeAll(() => {
  state = env.loadState();
  setup = env.loadSetup();
  alice = env.stateUser(state, 'alice');
  bob = env.stateUser(state, 'bob');
  p1 = setup.projects.p1;
  p4 = setup.projects.p4;
  weeklyReport = p1.files.find((f) => f.key === 'weeklyReport');
});

test('管理树/详情/编辑（owner）：目录折叠、项目与文件摘要编辑、项目删除入口', async ({ browser }) => {
  test.setTimeout(180_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, alice.username, alice.password);

  await page.getByTestId('nav-manage').click();
  await page.getByTestId('manage-page').waitFor();
  await page.getByTestId('manage-tree').waitFor({ timeout: 15000 });

  // 管理树连接器节点以名称（所有者）展示，不显示 shortId/UUID 主文本
  const treeConnector = page.getByTestId(`tree-connector-${setup.connector.connector_id}`);
  await treeConnector.waitFor({ timeout: 15000 });
  await expect(treeConnector).toContainText(setup.connector.name);
  await expect(treeConnector).toContainText(alice.display_name);
  expect(await treeConnector.innerText()).not.toContain(setup.connector.connector_id);

  // 连接器 → 项目 → 文件树
  await page.getByTestId(`tree-project-${p1.project_id}`).click();
  await page.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await expect(page.getByTestId('detail-project-name')).toHaveText(p1.name);
  await expect(page.getByTestId('project-discoverability')).toContainText('公开');
  await expect(page.getByTestId('project-connector-online')).toContainText('在线');
  await expect(page.getByTestId('project-access-summary')).toContainText('可直接获取');
  // 项目详情连接器显示名称+所有者；项目/连接器 ID 收进技术详情，主区域不出现 UUID
  await expect(page.getByTestId('project-connector-label')).toContainText(setup.connector.name);
  await expect(page.getByTestId('project-connector-label')).toContainText(alice.display_name);
  const projectMainText = await page.getByTestId('project-detail').innerText();
  expect(projectMainText).not.toContain(p1.project_id);
  expect(projectMainText).not.toContain(setup.connector.connector_id);
  await page.getByTestId('project-technical-details-toggle').click();
  await expect(page.getByTestId('project-technical-details')).toContainText(p1.project_id);
  await expect(page.getByTestId('project-technical-details')).toContainText(setup.connector.connector_id);
  await expect(page.getByTestId('delete-project-btn')).toBeVisible();
  await page.getByTestId('delete-project-btn').click();
  await page.getByTestId('delete-project-dialog').waitFor();
  await expect(page.getByTestId('delete-project-dialog')).toContainText('连接器上的原始数据不会被删除');
  await page.getByTestId('cancel-btn').click();
  await page.getByTestId('delete-project-dialog').waitFor({ state: 'detached' });
  await page.getByTestId(`tree-files-${p1.project_id}`).waitFor({ timeout: 15000 });
  await page.locator(`[data-testid="tree-file-${weeklyReport.file_id}"]`).waitFor({ timeout: 12000 });
  await ui.shot(page, 'manage-01-tree');

  // 目录折叠/展开
  const dirIncome = page.getByTestId('tree-dir-收入');
  await dirIncome.waitFor();
  await dirIncome.click();
  await expect(page.locator(`[data-testid="tree-file-${weeklyReport.file_id}"]`)).toHaveCount(0);
  await dirIncome.click();
  await expect(page.locator(`[data-testid="tree-file-${weeklyReport.file_id}"]`)).toBeVisible();

  // 文件详情：主区域不显示文件 ID/完整 SHA-256；展开技术详情后可查看与复制
  await page.locator(`[data-testid="tree-file-${weeklyReport.file_id}"]`).click();
  await page.getByTestId('file-detail').waitFor({ timeout: 15000 });
  const fileDetail = page.getByTestId('file-detail');
  await expect(fileDetail).toContainText(weeklyReport.path);
  await expect(page.getByTestId('file-access-status')).toContainText('所有者');
  const fileMainText = await fileDetail.innerText();
  expect(fileMainText).not.toContain(weeklyReport.file_id);
  expect(fileMainText).not.toContain(weeklyReport.content_hash);
  await fileDetail.getByTestId('file-technical-details-toggle').click();
  await expect(fileDetail.getByTestId('file-technical-details')).toContainText(weeklyReport.content_hash);
  await expect(fileDetail.getByTestId('file-technical-details')).toContainText(weeklyReport.file_id);
  await expect(page.getByTestId(`download-${weeklyReport.file_id}`)).toBeVisible();
  // 文件不支持单独删除（无按钮，仅有说明）
  expect(await page.getByRole('button', { name: /删除/ }).count()).toBe(0);
  await expect(page.getByTestId('no-delete-note')).toContainText('文件不支持单独删除');
  await ui.shot(page, 'manage-02-file-detail');

  // 编辑文件摘要（owner 可见 discoverability）
  await page.getByTestId('edit-file-btn').click();
  await page.getByTestId('edit-file-modal').waitFor();
  await expect(page.getByTestId('edit-file-discoverability')).toBeVisible();
  const newFileSummary = `${weeklyReport.summary}（已编辑-${setup.runId}）`;
  await page.getByTestId('edit-file-summary').fill(newFileSummary);
  await ui.shot(page, 'manage-03-edit-file');
  await page.getByTestId('edit-save').click();
  await page.getByTestId('edit-file-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(page, '文件已更新');
  await expect(page.getByTestId('file-detail-summary')).toContainText(`已编辑-${setup.runId}`, { timeout: 15000 });

  // 返回项目；编辑项目摘要与标签
  await page.getByTestId('back-to-project').click();
  await page.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await page.getByTestId('edit-project-btn').click();
  await page.getByTestId('edit-project-modal').waitFor();
  await expect(page.getByTestId('edit-project-discoverability')).toBeVisible();
  const newProjectSummary = `${p1.summary}（已编辑-${setup.runId}）`;
  await page.getByTestId('edit-project-summary').fill(newProjectSummary);
  await page.getByTestId('edit-project-tags').fill(`${p1.tags.join(', ')}, 已编辑标签`);
  await page.getByTestId('edit-save').click();
  await page.getByTestId('edit-project-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(page, '项目已更新');
  await expect(page.getByTestId('project-detail-summary')).toContainText(`已编辑-${setup.runId}`, { timeout: 15000 });
  await expect(page.getByTestId('project-detail-tags')).toContainText('已编辑标签');
  await ui.shot(page, 'manage-04-project-edited');

  // 未修改时保存应给出提示（不产生空请求）
  await page.getByTestId('edit-project-btn').click();
  await page.getByTestId('edit-project-modal').waitFor();
  await page.getByTestId('edit-save').click();
  await expect(page.getByTestId('edit-error')).toContainText('未检测到修改');
  await page.getByTestId('edit-cancel').click();
  await page.getByTestId('edit-project-modal').waitFor({ state: 'detached' });

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});

test('委托管理边界：owner 授予 manage_grants（L1 自动生效）；管理者只能改摘要/标签，不能改 discoverability，也不能管理未授权项目', async ({ browser }) => {
  test.setTimeout(180_000);
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const alicePage = await aliceCtx.newPage();
  const bobPage = await bobCtx.newPage();
  const aliceErrors = ui.trackConsole(alicePage);
  const bobErrors = ui.trackConsole(bobPage);

  await ui.login(alicePage, alice.username, alice.password);
  await ui.login(bobPage, bob.username, bob.password);

  // ---- alice 在管理页对 P4（L1 项目）授予 bob manage_grants（L1 例外：直接生效）----
  await alicePage.getByTestId('nav-manage').click();
  await alicePage.getByTestId('manage-page').waitFor();
  await alicePage.getByTestId(`tree-project-${p4.project_id}`).click();
  await alicePage.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await alicePage.getByTestId('grant-project-btn').click();
  await alicePage.getByTestId('grant-dialog').waitFor({ timeout: 15000 });
  // alice 非管理员：用可搜索用户选择器按姓名搜索并选择 bob；主标签显示“显示名（@用户名）”，UUID 仅在 tooltip/按 ID 搜索时出现
  const subjectInput = alicePage.getByTestId('grant-subject-user-id');
  await subjectInput.fill(bob.display_name);
  const subjectOption = alicePage.getByTestId('grant-subject-user-option').filter({ hasText: bob.username });
  await subjectOption.waitFor({ timeout: 15000 });
  await expect(subjectOption).toContainText(`${bob.display_name}（@${bob.username}）`);
  expect(await subjectOption.innerText()).not.toContain(bob.user_id);
  await expect(subjectOption).toHaveAttribute('title', new RegExp(bob.user_id));
  await subjectOption.click();
  await expect(subjectInput).toHaveValue(`${bob.display_name}（@${bob.username}）`);
  await alicePage.getByTestId('grant-action').selectOption('manage_grants');
  await alicePage.getByTestId('grant-purpose').fill(`WebE2E 委托管理验证 ${setup.runId}`);
  await alicePage.getByTestId('grant-days').fill('30');
  await ui.shot(alicePage, 'manage-05-grant-manage');
  await alicePage.getByTestId('grant-submit').click();
  await alicePage.getByTestId('grant-dialog').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(alicePage, '授权已生效');
  // 项目授权列表出现生效中的管理授权（bob）
  await alicePage.waitForTimeout(600);
  const activeGrant = alicePage.locator('[data-testid="resource-grants"] [data-grant-state="active"]').filter({ hasText: '管理授权' }).first();
  await activeGrant.waitFor({ timeout: 15000 });
  await expect(activeGrant).toContainText('生效中');
  // 资源所有者可通过授权候选人接口解析受益人显示名
  await expect(activeGrant).toContainText(`${bob.display_name}（${bob.username}）`);
  await ui.shot(alicePage, 'manage-06-manage-grant-active');

  // ---- bob（管理者）：可编辑 P4 摘要/标签；弹窗无 discoverability ----
  await bobPage.getByTestId('nav-manage').click();
  await bobPage.getByTestId('manage-page').waitFor();
  await bobPage.getByTestId(`tree-project-${p4.project_id}`).click();
  await bobPage.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await expect(bobPage.getByTestId('edit-project-btn')).toBeVisible();
  await expect(bobPage.getByTestId('delete-project-btn')).toHaveCount(0);
  await bobPage.getByTestId('edit-project-btn').click();
  await bobPage.getByTestId('edit-project-modal').waitFor();
  await expect(bobPage.getByTestId('edit-project-discoverability')).toHaveCount(0);
  await expect(bobPage.getByTestId('edit-discoverability-hint')).toContainText('只能修改摘要与标签');
  const bobSummary = `${p4.summary}（管理者编辑-${setup.runId}）`;
  await bobPage.getByTestId('edit-project-summary').fill(bobSummary);
  await ui.shot(bobPage, 'manage-07-manager-edit-modal');
  await bobPage.getByTestId('edit-save').click();
  await bobPage.getByTestId('edit-project-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(bobPage, '项目已更新');
  await expect(bobPage.getByTestId('project-detail-summary')).toContainText(`管理者编辑-${setup.runId}`, { timeout: 15000 });

  // 管理者可编辑 P4 文件摘要（无 discoverability 字段）
  const permFile = p4.files[0];
  await bobPage.getByTestId(`tree-file-${permFile.file_id}`).click();
  await bobPage.getByTestId('file-detail').waitFor({ timeout: 15000 });
  await expect(bobPage.getByTestId('edit-file-btn')).toBeVisible();
  await bobPage.getByTestId('edit-file-btn').click();
  await bobPage.getByTestId('edit-file-modal').waitFor();
  await expect(bobPage.getByTestId('edit-file-discoverability')).toHaveCount(0);
  await expect(bobPage.getByTestId('edit-discoverability-hint')).toContainText('只能修改摘要');
  await bobPage.getByTestId('edit-file-summary').fill(`${permFile.summary}（管理者编辑-${setup.runId}）`);
  await bobPage.getByTestId('edit-save').click();
  await bobPage.getByTestId('edit-file-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(bobPage, '文件已更新');
  await expect(bobPage.getByTestId('file-detail-summary')).toContainText('管理者编辑', { timeout: 15000 });

  // ---- 服务端裁决：bob 直接 API 改 P4 discoverability → 403；改摘要 → 200 ----
  const bobToken = await api.loginAs(state, 'bob');
  const discoverabilityDenied = await api.apiPost(state.base_url, bobToken.accessToken, '/projects/update', {
    query: { project_id: p4.project_id },
    body: { discoverability: 'hidden' },
  });
  expect(discoverabilityDenied.status).toBe(403);
  expect(discoverabilityDenied.body?.code).toBe('access.denied');
  const summaryAllowed = await api.apiPost(state.base_url, bobToken.accessToken, '/projects/update', {
    query: { project_id: p4.project_id },
    body: { project_summary: `${bobSummary}（API 摘要）` },
  });
  expect(summaryAllowed.status).toBe(200);
  expect(summaryAllowed.body?.project_summary).toContain('API 摘要');
  // 未被授予管理权的 P1：bob 不可编辑项目/文件，不能主动授权；直接 API 修改 → 403
  const p1Update = await api.apiPost(state.base_url, bobToken.accessToken, '/projects/update', {
    query: { project_id: p1.project_id },
    body: { project_summary: '越权修改' },
  });
  expect(p1Update.status).toBe(403);
  expect(p1Update.body?.code).toBe('access.denied');
  // 项目管理者直接 API 删除项目 → 403。
  const p4Delete = await api.apiPost(state.base_url, bobToken.accessToken, '/projects/delete', {
    query: { project_id: p4.project_id },
  });
  expect(p4Delete.status).toBe(403);
  expect(p4Delete.body?.code).toBe('access.denied');

  // ---- bob 在 P1 上无编辑/授权入口，L2 文件只有申请入口 ----
  await bobPage.getByTestId(`tree-project-${p1.project_id}`).click();
  await bobPage.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await expect(bobPage.getByTestId('edit-project-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId('delete-project-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId('grant-project-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId(`project-file-row-${weeklyReport.file_id}`)).toContainText('需申请');
  await expect(bobPage.getByTestId(`apply-${weeklyReport.file_id}`)).toBeVisible();
  await expect(bobPage.getByTestId(`edit-file-row-${weeklyReport.file_id}`)).toHaveCount(0);
  await expect(bobPage.getByTestId(`download-${weeklyReport.file_id}`)).toHaveCount(0);
  await ui.shot(bobPage, 'manage-08-bob-p1-no-edit');

  // ---- 文件级 manage_grants 可管理该文件授权，但不出现在可编辑 UI；服务端也拒绝改摘要 ----
  const aliceToken = await api.loginAs(state, 'alice');
  const fileManage = await api.apiPost(state.base_url, aliceToken.accessToken, '/grants/create', {
    body: {
      resources: [{ type: 'file', id: weeklyReport.file_id }],
      subject: { type: 'user', id: bob.user_id },
      action: 'manage_grants',
      purpose: `WebE2E 文件级委托管理验证 ${setup.runId}`,
      expires_in_days: 10,
    },
  });
  expect(fileManage.status).toBe(201);
  const fileManageId = fileManage.body?.grant_id;
  const fileManageApprove = await api.apiPost(state.base_url, aliceToken.accessToken, '/grants/approve', {
    query: { grant_id: fileManageId },
  });
  expect(fileManageApprove.status).toBe(200);
  expect(fileManageApprove.body?.state).toBe('active');
  // bob 重新进入 P1：无项目编辑/项目授权入口、文件行无编辑入口；文件详情无编辑按钮但有授权按钮。
  await bobPage.reload({ waitUntil: 'domcontentloaded' });
  await bobPage.getByTestId('manage-page').waitFor();
  await bobPage.getByTestId(`tree-project-${p1.project_id}`).click();
  await bobPage.getByTestId('project-detail').waitFor({ timeout: 15000 });
  await expect(bobPage.getByTestId('edit-project-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId('grant-project-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId(`edit-file-row-${weeklyReport.file_id}`)).toHaveCount(0);
  await bobPage.getByTestId(`tree-file-${weeklyReport.file_id}`).click();
  await bobPage.getByTestId('file-detail').waitFor({ timeout: 15000 });
  await expect(bobPage.getByTestId('edit-file-btn')).toHaveCount(0);
  await expect(bobPage.getByTestId('grant-file-btn')).toBeVisible();
  await ui.shot(bobPage, 'manage-09-file-manager-no-edit');
  // 服务端裁决：文件管理者直接 API 改摘要 → 403。
  const fileUpdate = await api.apiPost(state.base_url, bobToken.accessToken, '/files/update', {
    query: { file_id: weeklyReport.file_id },
    body: { summary: '文件管理者越权改摘要' },
  });
  expect(fileUpdate.status).toBe(403);
  expect(fileUpdate.body?.code).toBe('access.denied');
  // 清理：owner 撤销文件级管理权。
  const fileManageRevoke = await api.apiPost(state.base_url, aliceToken.accessToken, '/grants/revoke', {
    query: { grant_id: fileManageId },
  });
  expect(fileManageRevoke.status).toBe(200);

  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  await bobCtx.close();
  await aliceCtx.close();
});

test('项目所有者通过管理页删除项目：确认后清理中心目录与索引，接口随即 404', async ({ browser }) => {
  test.setTimeout(180_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, alice.username, alice.password);
  await page.getByTestId('nav-manage').click();
  await page.getByTestId('manage-page').waitFor();
  await page.getByTestId(`tree-project-${p4.project_id}`).click();
  await page.getByTestId('project-detail').waitFor({ timeout: 15000 });

  // 经页面确认删除（仅中心侧；不删除连接器原始数据）。
  await page.getByTestId('delete-project-btn').click();
  await page.getByTestId('delete-project-dialog').waitFor();
  await page.getByTestId('confirm-btn').click();
  await page.getByTestId('delete-project-dialog').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(page, '项目已从中心删除');
  await expect(page.getByTestId(`tree-project-${p4.project_id}`)).toHaveCount(0);
  await ui.shot(page, 'manage-10-project-deleted');

  // 服务端已不可见；审计保留 project.delete allow。
  const aliceToken = await api.loginAs(state, 'alice');
  const detail = await api.apiPost(state.base_url, aliceToken.accessToken, '/projects/detail', {
    query: { project_id: p4.project_id },
  });
  expect(detail.status).toBe(404);
  const audit = await api.apiPost(state.base_url, aliceToken.accessToken, '/audit/query', {
    query: { action: 'project.delete', actor_id: alice.user_id, page: 1, page_size: 20 },
  });
  expect(audit.status).toBe(200);
  const events = audit.body?.items || [];
  expect(events.some((e) => e.action === 'project.delete' && e.decision === 'allow' && e.resource?.project_id === p4.project_id)).toBe(true);

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});
