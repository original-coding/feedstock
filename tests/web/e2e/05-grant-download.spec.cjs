'use strict';
// 05 申请-审批-下载：bob 在发现页申请 L2 → alice 在待办批准 → bob 通过中心 ticket 直连连接器下载并校验
// 文件字节与 SHA-256（浏览器下载事件）→ alice 撤销 → bob 失去下载资格且直接 API 被拒；
// 另含拒绝/撤回流程与连接器离线下载失败（problem 信息）。
const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const path = require('node:path');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let alice;
let bob;
let p1;
let p2;
let p3;
let weeklyReport;
let plan;
let offlineDoc;
let metrics;

test.beforeAll(() => {
  state = env.loadState();
  setup = env.loadSetup();
  alice = env.stateUser(state, 'alice');
  bob = env.stateUser(state, 'bob');
  p1 = setup.projects.p1;
  p2 = setup.projects.p2;
  p3 = setup.projects.p3;
  weeklyReport = p1.files.find((f) => f.key === 'weeklyReport');
  plan = p1.files.find((f) => f.key === 'plan');
  offlineDoc = p2.files.find((f) => f.key === 'offlineDoc');
  metrics = p3.files.find((f) => f.key === 'metrics');
});

async function saveDownload(page, trigger, targetPath) {
  const downloadPromise = page.waitForEvent('download', { timeout: 20_000 });
  await trigger.click();
  const download = await downloadPromise;
  env.ensureDir(path.dirname(targetPath));
  await download.saveAs(targetPath);
  return { suggestedFilename: download.suggestedFilename(), bytes: fs.readFileSync(targetPath) };
}

test('申请-审批-下载-校验-撤销：L2 授权闭环、L1 直接下载、撤销后失败', async ({ browser }) => {
  test.setTimeout(240_000);
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true, acceptDownloads: true });
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobPage = await bobCtx.newPage();
  const alicePage = await aliceCtx.newPage();
  const bobErrors = ui.trackConsole(bobPage);
  const aliceErrors = ui.trackConsole(alicePage);
  const purpose = `WebE2E 回款周报申请 ${setup.runId}`;

  await ui.login(bobPage, bob.username, bob.password);
  await ui.login(alicePage, alice.username, alice.password);

  // ---- 1) bob 在发现页申请 P1 L2 文件 ----
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p1.name });
  const p1Card = ui.card(bobPage, p1.name);
  await p1Card.waitFor({ timeout: 15_000 });
  await expect(p1Card.getByTestId(`matched-file-${weeklyReport.file_id}`)).toContainText('需申请');
  await p1Card.getByTestId(`apply-${weeklyReport.file_id}`).click();
  const applyDialog = bobPage.getByTestId('apply-dialog');
  await applyDialog.waitFor();
  await expect(applyDialog.getByTestId('apply-resource')).toContainText(weeklyReport.path);
  await bobPage.getByTestId('apply-purpose').fill(purpose);
  await ui.shot(bobPage, 'grant-01-apply-dialog');
  await bobPage.getByTestId('apply-submit').click();
  await applyDialog.waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(bobPage, '访问申请已提交');
  // 申请后刷新为审批中（不可下载）
  await expect(p1Card.getByTestId(`matched-access-${weeklyReport.file_id}`)).toContainText('审批中', { timeout: 15_000 });
  await expect(p1Card.getByTestId(`download-${weeklyReport.file_id}`)).toHaveCount(0);
  await ui.shot(bobPage, 'grant-02-pending');

  // ---- 2) alice 在待办看到申请并批准 ----
  await alicePage.getByTestId('nav-todos').click();
  await alicePage.getByTestId('todos-page').waitFor();
  const todoCard = alicePage.locator('[data-testid="todo-card"]').filter({ hasText: purpose }).first();
  await todoCard.waitFor({ timeout: 15_000 });
  const todoText = await todoCard.innerText();
  expect(todoText).toContain(p1.name);
  expect(todoText).toContain(weeklyReport.path);
  expect(todoText).toContain(`${bob.display_name}（${bob.username}）`); // 资源所有者可解析申请人显示名
  expect(todoText).toContain(purpose);
  expect(todoText).toContain('待审批截止');
  await expect(todoCard.getByTestId('grant-requested-days')).toContainText('90 天');
  // 主卡片不显示授权 ID / 文件 UUID；展开技术详情后可查看与复制
  const todoGrantId = await todoCard.getAttribute('data-grant-id');
  expect(todoGrantId).toBeTruthy();
  expect(todoText).not.toContain(todoGrantId);
  expect(todoText).not.toContain(weeklyReport.file_id);
  await todoCard.getByTestId('grant-technical-details-toggle').click();
  await expect(todoCard.getByTestId('grant-technical-details')).toContainText(todoGrantId);
  await expect(todoCard.getByTestId('grant-technical-details')).toContainText(weeklyReport.file_id);
  await todoCard.getByTestId('grant-technical-details-toggle').click();
  await ui.shot(alicePage, 'grant-03-todo-incoming');
  await todoCard.getByTestId('approve-btn').click();
  await alicePage.getByTestId('decision-dialog').waitFor();
  await ui.shot(alicePage, 'grant-04-approve-confirm');
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('decision-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(alicePage, '已批准申请');
  await alicePage.waitForTimeout(700);
  const stillIncoming = await alicePage.locator('[data-testid="todo-card"]').filter({ hasText: purpose }).count();
  expect(stillIncoming).toBe(0);

  // ---- 3) bob 重新加载：已授权 → 下载 L2 与 L1 文件，校验字节与 SHA-256 ----
  await bobPage.reload({ waitUntil: 'domcontentloaded' });
  await bobPage.getByTestId('discover-page').waitFor({ timeout: 20_000 });
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p1.name });
  const p1Card2 = ui.card(bobPage, p1.name);
  await expect(p1Card2.getByTestId(`matched-access-${weeklyReport.file_id}`)).toContainText('已授权', { timeout: 15_000 });
  await expect(p1Card2.getByTestId(`download-${weeklyReport.file_id}`)).toBeVisible();

  const dlDir = path.join(env.OUT_DIR, 'downloads');
  const l2 = await saveDownload(
    bobPage,
    p1Card2.getByTestId(`download-${weeklyReport.file_id}`),
    path.join(dlDir, `${setup.runId}-weekly.md`),
  );
  expect(l2.suggestedFilename).toBe(weeklyReport.basename);
  expect(api.sha256Hex(l2.bytes)).toBe(weeklyReport.content_hash);
  expect(l2.bytes.toString('utf8')).toBe(weeklyReport.content);
  await ui.waitToast(bobPage, 'SHA-256 校验通过');
  await ui.shot(bobPage, 'grant-05-download-success');

  // L1 文件直接下载（无需申请）
  const l1 = await saveDownload(
    bobPage,
    p1Card2.getByTestId(`download-${plan.file_id}`),
    path.join(dlDir, `${setup.runId}-plan.md`),
  );
  expect(l1.suggestedFilename).toBe(plan.basename);
  expect(api.sha256Hex(l1.bytes)).toBe(plan.content_hash);
  expect(l1.bytes.toString('utf8')).toBe(plan.content);

  // 页面/URL 不出现 ticket/access token 明文
  const bodyText = await bobPage.locator('body').innerText();
  expect(bodyText).not.toMatch(/fst_[A-Za-z0-9_-]{16,}/);
  expect(bobPage.url()).not.toMatch(/eyJ|access_token|fst_/);

  // ---- 4) alice 在授权页撤销 ----
  await alicePage.getByTestId('nav-grants').click();
  await alicePage.getByTestId('grants-page').waitFor();
  const grantCard = alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first();
  await grantCard.waitFor({ timeout: 15_000 });
  await expect(grantCard).toHaveAttribute('data-grant-state', 'active');
  await expect(grantCard.getByTestId('grant-state')).toContainText('生效中');
  await expect(grantCard.getByTestId('grant-action')).toContainText('获取原文');
  // 主卡片不显示授权 ID / 文件 UUID，资源以名称/路径展示；技术详情展开后可查看原始 ID
  const grantId = await grantCard.getAttribute('data-grant-id');
  expect(grantId).toBeTruthy();
  const grantCardText = await grantCard.innerText();
  expect(grantCardText).toContain(p1.name);
  expect(grantCardText).toContain(weeklyReport.path);
  expect(grantCardText).not.toContain(grantId);
  expect(grantCardText).not.toContain(weeklyReport.file_id);
  await grantCard.getByTestId('grant-technical-details-toggle').click();
  await expect(grantCard.getByTestId('grant-technical-details')).toContainText(grantId);
  await expect(grantCard.getByTestId('grant-technical-details')).toContainText(weeklyReport.file_id);
  await grantCard.getByTestId('grant-technical-details-toggle').click();
  await ui.shot(alicePage, 'grant-06-grants-active');

  // 授权资源筛选：选择器按可见项目/文件筛选（不输入 UUID）；高级按 ID 筛选折叠
  await expect(alicePage.getByTestId('grants-advanced-filters')).toHaveCount(0);
  await expect(alicePage.locator(`[data-testid="grant-filter-project"] option[value="${p1.project_id}"]`)).toHaveCount(1, { timeout: 15000 });
  // 1) 选择项目 -> 提交后请求带 resource_type=project&resource_id=<p1>
  await alicePage.getByTestId('grant-filter-project').selectOption(p1.project_id);
  let reqP = alicePage.waitForRequest((r) => r.url().includes('/api/v1/grants/list') && r.method() === 'POST');
  await alicePage.getByTestId('grants-filter-submit').click();
  let req = await reqP;
  let params = new URL(req.url()).searchParams;
  expect(params.get('resource_type')).toBe('project');
  expect(params.get('resource_id')).toBe(p1.project_id);
  await alicePage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  await expect(alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first()).toBeVisible();
  // 选择器筛选不应自动展开“高级筛选（按 ID）”
  await expect(alicePage.getByTestId('grants-advanced-filters')).toHaveCount(0);
  // 2) 切换资源类型=文件，选择 p1 下 收入/周报.md -> resource_type=file&resource_id=<file>
  await alicePage.getByTestId('grant-filter-resource-type').selectOption('file');
  await expect(alicePage.locator(`[data-testid="grant-filter-file"] option[value="${weeklyReport.file_id}"]`)).toHaveCount(1, { timeout: 15000 });
  await alicePage.getByTestId('grant-filter-file').selectOption(weeklyReport.file_id);
  reqP = alicePage.waitForRequest((r) => r.url().includes('/api/v1/grants/list') && r.method() === 'POST');
  await alicePage.getByTestId('grants-filter-submit').click();
  req = await reqP;
  params = new URL(req.url()).searchParams;
  expect(params.get('resource_type')).toBe('file');
  expect(params.get('resource_id')).toBe(weeklyReport.file_id);
  await alicePage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  await expect(alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first()).toBeVisible();
  await expect(alicePage.getByTestId('grants-advanced-filters')).toHaveCount(0);
  // 3) 重置后使用折叠的“高级筛选（按 ID）”；提交后自动展开且提示当前按 ID 筛选
  await alicePage.getByTestId('grants-filter-reset').click();
  await expect(alicePage.getByTestId('grants-advanced-filters')).toHaveCount(0);
  await alicePage.waitForTimeout(300);
  await alicePage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  await alicePage.getByTestId('grants-advanced-toggle').click();
  await expect(alicePage.getByTestId('grants-advanced-filters')).toBeVisible();
  await alicePage.getByTestId('grant-filter-resource-id').fill(p1.project_id);
  reqP = alicePage.waitForRequest((r) => r.url().includes('/api/v1/grants/list') && r.method() === 'POST');
  await alicePage.getByTestId('grants-filter-submit').click();
  req = await reqP;
  params = new URL(req.url()).searchParams;
  expect(params.get('resource_id')).toBe(p1.project_id);
  await alicePage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  await expect(alicePage.getByTestId('grants-id-filter-note')).toBeVisible();
  await expect(alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first()).toBeVisible();
  await ui.shot(alicePage, 'grant-06b-grants-advanced-filter');
  // 清除 ID 条件并按默认列表继续撤销
  await alicePage.getByTestId('grants-clear-id-filters').click();
  await alicePage.waitForTimeout(300);
  await alicePage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  const grantCardAgain = alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first();
  await grantCardAgain.waitFor({ timeout: 15000 });
  await grantCardAgain.getByTestId('grant-revoke-btn').click();
  await alicePage.getByTestId('grant-revoke-dialog').waitFor();
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('grant-revoke-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(alicePage, '已撤销');
  await expect
    .poll(async () => alicePage.locator('[data-testid="grant-card"]').filter({ hasText: purpose }).first().getAttribute('data-grant-state'), {
      timeout: 15_000,
      message: '撤销后授权状态应为 revoked',
    })
    .toBe('revoked');
  await ui.shot(alicePage, 'grant-07-grants-revoked');

  // ---- 5) 撤销后 bob 不能下载；直接 API 也 403 ----
  await bobPage.reload({ waitUntil: 'domcontentloaded' });
  await bobPage.getByTestId('discover-page').waitFor({ timeout: 20_000 });
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p1.name });
  const p1Card3 = ui.card(bobPage, p1.name);
  await expect(p1Card3.getByTestId(`matched-access-${weeklyReport.file_id}`)).toContainText('需申请', { timeout: 15_000 });
  await expect(p1Card3.getByTestId(`download-${weeklyReport.file_id}`)).toHaveCount(0);
  await expect(p1Card3.getByTestId(`apply-${weeklyReport.file_id}`)).toBeVisible();
  await ui.shot(bobPage, 'grant-08-after-revoke');

  const bobToken = await api.loginAs(state, 'bob');
  const denied = await api.apiPost(state.base_url, bobToken.accessToken, '/files/fetch-ticket', {
    query: { file_id: weeklyReport.file_id },
  });
  expect(denied.status).toBe(403);
  expect(denied.body?.code).toBe('access.denied');

  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  await aliceCtx.close();
  await bobCtx.close();
});

test('拒绝申请（带原因）与申请人撤回：状态与待办正确更新', async ({ browser }) => {
  test.setTimeout(180_000);
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobPage = await bobCtx.newPage();
  const alicePage = await aliceCtx.newPage();
  const bobErrors = ui.trackConsole(bobPage);
  const aliceErrors = ui.trackConsole(alicePage);
  const rejectPurpose = `WebE2E 拒绝测试 ${setup.runId}`;
  const withdrawPurpose = `WebE2E 撤回测试 ${setup.runId}`;

  await ui.login(bobPage, bob.username, bob.password);
  await ui.login(alicePage, alice.username, alice.password);

  async function bobApply(purpose) {
    await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p3.name });
    const card = ui.card(bobPage, p3.name);
    await card.waitFor({ timeout: 15_000 });
    await card.getByTestId(`apply-${metrics.file_id}`).click();
    await bobPage.getByTestId('apply-dialog').waitFor();
    await bobPage.getByTestId('apply-purpose').fill(purpose);
    await bobPage.getByTestId('apply-submit').click();
    await bobPage.getByTestId('apply-dialog').waitFor({ state: 'detached', timeout: 15_000 });
    await ui.waitToast(bobPage, '访问申请已提交');
    await expect(card.getByTestId(`matched-access-${metrics.file_id}`)).toContainText('审批中', { timeout: 15_000 });
  }

  // ---- 拒绝 ----
  await bobApply(rejectPurpose);
  await alicePage.getByTestId('nav-todos').click();
  await alicePage.getByTestId('todos-page').waitFor();
  const rejectCard = alicePage.locator('[data-testid="todo-card"]').filter({ hasText: rejectPurpose }).first();
  await rejectCard.waitFor({ timeout: 15_000 });
  await expect(rejectCard).toContainText(p3.name);
  await expect(rejectCard).toContainText(metrics.path);
  await rejectCard.getByTestId('reject-btn').click();
  await alicePage.getByTestId('decision-dialog').waitFor();
  await alicePage.getByTestId('reject-reason').fill('用途说明不足，请补充使用范围（WebE2E）');
  await ui.shot(alicePage, 'grant-09-reject-confirm');
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('decision-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(alicePage, '已拒绝该申请');
  await alicePage.waitForTimeout(700);
  expect(await alicePage.locator('[data-testid="todo-card"]').filter({ hasText: rejectPurpose }).count()).toBe(0);

  // bob 重新搜索：恢复“需申请”
  await bobPage.reload({ waitUntil: 'domcontentloaded' });
  await bobPage.getByTestId('discover-page').waitFor({ timeout: 20_000 });
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p3.name });
  await expect(ui.card(bobPage, p3.name).getByTestId(`matched-access-${metrics.file_id}`)).toContainText('需申请', { timeout: 15_000 });

  // 被拒绝的申请不出现在 bob 的“我发起的待审批申请”中
  await bobPage.getByTestId('nav-todos').click();
  await bobPage.getByTestId('todos-page').waitFor();
  await bobPage.waitForTimeout(700);
  expect(await bobPage.locator('[data-testid="todo-card"]').filter({ hasText: rejectPurpose }).count()).toBe(0);

  // ---- 撤回 ----
  await bobPage.getByTestId('nav-discover').click();
  await bobPage.getByTestId('discover-page').waitFor();
  await bobApply(withdrawPurpose);

  await bobPage.getByTestId('nav-todos').click();
  await bobPage.getByTestId('todos-page').waitFor();
  const mineCard = bobPage.locator('[data-testid="todo-card"]').filter({ hasText: withdrawPurpose }).first();
  await mineCard.waitFor({ timeout: 15_000 });
  await expect(mineCard.getByTestId('withdraw-btn')).toBeVisible();
  await ui.shot(bobPage, 'grant-10-bob-mine');
  await mineCard.getByTestId('withdraw-btn').click();
  await bobPage.getByTestId('withdraw-dialog').waitFor();
  await bobPage.getByTestId('confirm-btn').click();
  await bobPage.getByTestId('withdraw-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(bobPage, '已撤回申请');
  await bobPage.waitForTimeout(700);
  expect(await bobPage.locator('[data-testid="todo-card"]').filter({ hasText: withdrawPurpose }).count()).toBe(0);

  // 撤回后 alice 待办不再出现该申请；bob 重新搜索恢复需申请
  await alicePage.reload({ waitUntil: 'domcontentloaded' });
  await alicePage.getByTestId('todos-page').waitFor({ timeout: 20_000 });
  await alicePage.waitForTimeout(700);
  expect(await alicePage.locator('[data-testid="todo-card"]').filter({ hasText: withdrawPurpose }).count()).toBe(0);
  await bobPage.getByTestId('nav-discover').click();
  await bobPage.getByTestId('discover-page').waitFor();
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p3.name });
  await expect(ui.card(bobPage, p3.name).getByTestId(`matched-access-${metrics.file_id}`)).toContainText('需申请', { timeout: 15_000 });

  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  await aliceCtx.close();
  await bobCtx.close();
});

test('连接器离线：发现标记离线、下载失败展示 problem 信息（connector.offline）、不触发保存', async ({ browser }) => {
  test.setTimeout(180_000);
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true, acceptDownloads: true });
  const alicePage = await aliceCtx.newPage();
  const bobPage = await bobCtx.newPage();
  const aliceErrors = ui.trackConsole(alicePage);
  const bobErrors = ui.trackConsole(bobPage);

  await ui.login(alicePage, alice.username, alice.password);
  await ui.login(bobPage, bob.username, bob.password);

  // alice 在连接器页撤销测试连接器凭据 → 连接器立即离线
  await alicePage.getByTestId('nav-connectors').click();
  await alicePage.getByTestId('connectors-page').waitFor();
  const testCard = alicePage.locator(`[data-testid="connector-card"][data-connector-id="${setup.connector.connector_id}"]`);
  await testCard.waitFor({ timeout: 15_000 });
  await expect(testCard.getByTestId('connector-online-badge')).toContainText('在线');
  await testCard.getByTestId('connector-revoke-btn').click();
  await alicePage.getByTestId('connector-confirm-dialog').waitFor();
  await ui.shot(alicePage, 'offline-01-revoke-connector');
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('connector-confirm-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(alicePage, '凭据已撤销');
  await expect(testCard.getByTestId('connector-revoked-badge')).toBeVisible({ timeout: 12_000 });
  await expect(testCard.getByTestId('connector-online-badge')).toContainText('离线');
  await ui.shot(alicePage, 'offline-02-connector-revoked');

  // bob 发现页：P2 标记离线；L1 文件仍展示描述符，但下载失败并显示 problem 信息
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword', projectName: p2.name });
  const p2Card = ui.card(bobPage, p2.name);
  await p2Card.waitFor({ timeout: 15_000 });
  await expect(p2Card.getByTestId('project-connector-status')).toContainText('离线');
  await expect(p2Card.getByTestId('project-offline-note')).toContainText('连接器离线');
  await expect(p2Card.getByTestId(`matched-file-${offlineDoc.file_id}`)).toContainText('可直接获取');
  await ui.shot(bobPage, 'offline-03-discover-offline');

  let downloadTriggered = false;
  bobPage.on('download', () => {
    downloadTriggered = true;
  });
  await p2Card.getByTestId(`download-${offlineDoc.file_id}`).click();
  const errToast = await ui.waitToast(bobPage, '下载失败', 20_000);
  const errText = await errToast.innerText();
  expect(errText).toContain('连接器离线');
  expect(errText).toContain('connector.offline');
  await bobPage.waitForTimeout(800);
  expect(downloadTriggered, '离线失败时不应触发文件保存').toBe(false);
  await ui.shot(bobPage, 'offline-04-download-failed');

  // 直接 API：fetch-ticket 返回 409 connector.offline
  const bobToken = await api.loginAs(state, 'bob');
  const ticketRes = await api.apiPost(state.base_url, bobToken.accessToken, '/files/fetch-ticket', {
    query: { file_id: offlineDoc.file_id },
  });
  expect(ticketRes.status).toBe(409);
  expect(ticketRes.body?.code).toBe('connector.offline');

  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  await bobCtx.close();
  await aliceCtx.close();
});
