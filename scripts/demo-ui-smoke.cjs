'use strict';
// 演示环境 UI 冒烟（可选）：真实 Chrome 登录各演示账号、核对示例数据与下载 hash，并截图到 tmp/demo/screenshots。
// T22：语义回归（“招聘数据”首位招聘面试题库且数据治理规范排后；“FAQ”语义命中客服常见问题）+ 查询参数 API 断言
// （top_k/candidate_k 生效、向量 floors 仅作用于向量通道、rrf_k/组权重被接受；422 校验由 Go/E2E 契约测试覆盖，
// 不在浏览器内触发以避免预期 4xx 网络错误污染控制台断言）；共 32 项检查、26 张截图。
// 运行：HOME="$PWD/.browser-tmp/home" NODE_PATH=/opt/dsh-e2e/node_modules node scripts/demo-ui-smoke.cjs
// 依赖：演示环境已由 scripts/demo-up.sh 启动；独立演示部署在部署目录 app/ 内运行并设 DEMO_BASE_URL=https://localhost:8543；
// 本机 Chrome 与全局 Playwright（见 docs/web.md）。
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const { chromium } = require('playwright');

const ROOT = path.resolve(__dirname, '..');
const BASE = process.env.DEMO_BASE_URL || 'https://localhost:8443';
const SHOTS = path.join(ROOT, 'tmp/demo/screenshots');
const DL = path.join(ROOT, 'tmp/demo/downloads');
const info = JSON.parse(fs.readFileSync(path.join(ROOT, 'tmp/demo/demo-info.json'), 'utf8'));
const results = [];

function ok(cond, msg) { if (!cond) throw new Error(msg); results.push(msg); }
function sha256(p) { return crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex'); }
async function shot(page, name) { await page.screenshot({ path: path.join(SHOTS, name + '.png'), fullPage: true }); }

async function login(browser, who) {
  const acct = info.accounts[who];
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1440, height: 950 }, acceptDownloads: true });
  const page = await ctx.newPage();
  const localErrors = [];
  page.on('console', (m) => { if (m.type() === 'error') localErrors.push('console: ' + m.text()); });
  page.on('pageerror', (e) => localErrors.push('pageerror: ' + e.message));
  await page.goto(BASE + '/login', { waitUntil: 'domcontentloaded' });
  await page.getByTestId('login-username').fill(acct.username);
  await page.getByTestId('login-password').fill(acct.password);
  await page.getByTestId('login-submit').click();
  await page.waitForURL('**/discover', { timeout: 25000 });
  await page.getByTestId('discover-page').waitFor({ timeout: 20000 });
  await page.getByTestId('current-user-name').waitFor();
  return { ctx, page, localErrors };
}

async function waitSearch(page) {
  await page.waitForFunction(() => {
    const el = document.querySelector('[data-testid="result-count"]');
    return el && el.textContent && el.textContent.length > 0;
  }, null, { timeout: 15000 });
  await page.waitForTimeout(400);
}

// 同源 fetch 携带会话 cookie 调用 /api/v1/search，用于校验 T22 查询参数（不改变页面状态、不新增截图）。
async function apiSearch(page, params) {
  const qs = new URLSearchParams(params).toString();
  return page.evaluate(async (url) => {
    const r = await fetch(url, { method: 'POST', credentials: 'include', headers: { Accept: 'application/json' } });
    let body = null;
    try { body = await r.json(); } catch (_) { body = null; }
    return { status: r.status, body };
  }, '/api/v1/search?' + qs);
}
function apiNames(res) {
  return ((res && res.body && res.body.items) || []).map((it) => it.project_name);
}

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  fs.mkdirSync(DL, { recursive: true });
  const browser = await chromium.launch({
    executablePath: '/opt/google/chrome/chrome',
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--ignore-certificate-errors', '--disable-gpu'],
  });

  // ---------- 李娜 ----------
  {
    const { ctx, page, localErrors } = await login(browser, 'lina');
    await shot(page, '01-lina-discover');
    const names = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(names.includes('运营周会') && names.includes('客户成功案例库') && names.includes('研发知识库'), '李娜发现页包含运营周会/客户成功案例库/研发知识库');
    ok(!names.includes('高管驾驶舱'), '李娜发现页不显示 hidden 项目高管驾驶舱');
    ok(names.slice(0, 4).join('|') === '运营周会|客户成功案例库|研发知识库|市场活动素材', '李娜默认排序前四为 运营周会/客户成功案例库/研发知识库/市场活动素材，实际=' + names.slice(0, 4).join('|'));
    ok((await page.locator('[data-testid="project-card"]').count()) === 10, '李娜发现页第一页 10 张卡片（共 11 个项目，分页可演示）');

    await page.getByTestId('search-q').fill('收入');
    await page.getByTestId('search-mode').selectOption('keyword');
    await page.getByTestId('search-submit').click();
    await waitSearch(page);
    let n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2.includes('运营周会'), '关键词“收入”命中运营周会');
    await shot(page, '02-lina-search-keyword');

    await page.getByTestId('search-q').fill('回款');
    await page.getByTestId('search-mode').selectOption('semantic');
    await page.getByTestId('search-submit').click();
    await page.waitForTimeout(1200);
    await waitSearch(page);
    n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2.includes('运营周会'), '语义检索“回款”命中运营周会');
    await shot(page, '03-lina-search-semantic');

    // T22 回归：FAQ 在 semantic 模式下经项目标签（FAQ）与文件路径（客服/FAQ.md）命中客服常见问题。
    await page.getByTestId('search-q').fill('FAQ');
    await page.getByTestId('search-mode').selectOption('semantic');
    await page.getByTestId('search-submit').click();
    await page.waitForTimeout(1200);
    await waitSearch(page);
    n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2.includes('客服常见问题'), '语义检索“FAQ”命中客服常见问题（标签/路径词法），实际=' + n2.join('|'));

    // 回归：项目名称/标签参与检索；T22 加权 RRF 下“招聘数据”首位为招聘面试题库，
    // 相关弱匹配（如数据治理规范，因“数据”）可以出现但必须排在后面。
    await page.getByTestId('search-q').fill('招聘数据');
    await page.getByTestId('search-mode').selectOption('semantic');
    await page.getByTestId('search-submit').click();
    await page.waitForTimeout(1200);
    await waitSearch(page);
    n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2[0] === '招聘面试题库', '语义检索“招聘数据”首位为招聘面试题库，实际=' + n2.join('|'));
    ok(n2.indexOf('数据治理规范') < 0 || n2.indexOf('招聘面试题库') < n2.indexOf('数据治理规范'), '语义检索“招聘数据”中相关弱匹配排在招聘面试题库之后，实际=' + n2.join('|'));

    await page.getByTestId('search-q').fill('招聘');
    await page.getByTestId('search-mode').selectOption('keyword');
    await page.getByTestId('search-submit').click();
    await page.waitForTimeout(600);
    await waitSearch(page);
    n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2.includes('招聘面试题库'), '关键词“招聘”经项目名称/标签命中招聘面试题库，实际=' + n2.join('|'));

    await page.getByTestId('search-q').fill('客户案例');
    await page.getByTestId('search-mode').selectOption('hybrid');
    await page.getByTestId('search-submit').click();
    await page.waitForTimeout(1000);
    await waitSearch(page);
    n2 = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(n2.includes('客户成功案例库'), '混合检索“客户案例”命中客户成功案例库');
    await shot(page, '04-lina-search-hybrid');

    // T22 查询参数 API 断言（同源 fetch + 会话 cookie；不改变页面展示、不新增截图）。
    {
      const base = { q: '招聘数据', search_mode: 'semantic' };
      let r = await apiSearch(page, { ...base, candidate_k: 100, page_size: 100 });
      let names = apiNames(r);
      ok(r.status === 200 && names.length > 1, '查询参数基线（page_size=100）语义“招聘数据”返回多条候选，实际=' + r.status + '/' + names.length);

      r = await apiSearch(page, { ...base, top_k: 1 });
      names = apiNames(r);
      ok(r.status === 200 && names.length === 1 && names[0] === '招聘面试题库', '查询参数 top_k=1 生效：仅返回 1 条且为招聘面试题库，实际=' + r.status + '/' + names.join('|'));

      r = await apiSearch(page, { ...base, candidate_k: 1, page_size: 10 });
      names = apiNames(r);
      ok(r.status === 200 && names.length === 1, '查询参数 candidate_k=1 生效：融合池仅 1 条，实际=' + r.status + '/' + names.join('|'));

      r = await apiSearch(page, { ...base, semantic_min_score: 1, metadata_min_score: 1, page_size: 10 });
      names = apiNames(r);
      ok(r.status === 200 && names.length === 2 && names.includes('招聘面试题库') && names.includes('数据治理规范'), '向量下限仅作用于向量通道：floors=1 时仅词法命中 招聘面试题库/数据治理规范，实际=' + r.status + '/' + names.join('|'));

      r = await apiSearch(page, { q: '招聘数据', search_mode: 'semantic', rrf_k: 60, candidate_k: 20, lexical_weight: 1, metadata_weight: 1, semantic_weight: 1, top_k: 2 });
      names = apiNames(r);
      ok(r.status === 200 && names.length === 2 && names[0] === '招聘面试题库', 'T22 查询参数（rrf_k/candidate_k/三种权重/top_k）均被接受且 top_k=2 生效，首位招聘面试题库，实际=' + r.status + '/' + names.join('|'));
    }

    await page.getByTestId('search-reset').click().catch(() => {});
    await waitSearch(page);
    const caseCard = page.locator('[data-testid="project-card"]', { hasText: '客户成功案例库' });
    await caseCard.locator('[data-testid="project-detail-btn"]').click();
    await page.getByTestId('detail-files').waitFor({ timeout: 10000 });
    await shot(page, '05-lina-case-detail');
    const caseInfo = info.projects.case.files['客户/案例复盘.md'];
    ok(await page.getByTestId('detail-file-' + caseInfo.file_id).count() === 1, '案例详情包含 客户/案例复盘.md');
    const dlPromise = page.waitForEvent('download', { timeout: 30000 });
    await page.getByTestId('download-' + caseInfo.file_id).click();
    const dl = await dlPromise;
    const savePath = path.join(DL, dl.suggestedFilename());
    await dl.saveAs(savePath);
    ok(sha256(savePath) === caseInfo.content_hash, '浏览器下载文件 SHA-256 与描述符一致（' + dl.suggestedFilename() + '）');
    await page.getByTestId('detail-close').click();
    await page.waitForTimeout(300);

    await page.getByTestId('nav-todos').click(); await page.getByTestId('todos-page').waitFor(); await page.waitForTimeout(500); await shot(page, '06-lina-todos');
    await page.getByTestId('nav-grants').click(); await page.getByTestId('grants-page').waitFor(); await page.waitForTimeout(700); await shot(page, '07-lina-grants');
    await page.getByTestId('nav-manage').click(); await page.getByTestId('manage-page').waitFor(); await page.waitForTimeout(1000); await shot(page, '08-lina-manage');
    await page.getByTestId('nav-pats').click(); await page.waitForTimeout(700); await shot(page, '09-lina-pats');
    await page.getByTestId('nav-audit').click(); await page.waitForTimeout(1000); await shot(page, '10-lina-audit');
    ok(localErrors.length === 0, '李娜会话无控制台/页面错误: ' + localErrors.join(' | '));
    await ctx.close();
  }

  // ---------- 张伟 ----------
  {
    const { ctx, page, localErrors } = await login(browser, 'zhangwei');
    await shot(page, '11-zhangwei-discover');
    const names = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(names.includes('高管驾驶舱'), '张伟（owner）发现页可见 hidden 项目高管驾驶舱');
    await page.getByTestId('nav-todos').click(); await page.getByTestId('todos-page').waitFor(); await page.waitForTimeout(800); await shot(page, '12-zhangwei-todos');
    const incoming = await page.getByTestId('incoming-count').textContent();
    ok((incoming || '').trim() === '2', '张伟待办 incoming 应为 2，实际=' + incoming);
    const todoText = await page.getByTestId('incoming-section').innerText();
    ok(todoText.includes('李娜') && todoText.includes('陈静'), '张伟待办显示申请人显示名（李娜/陈静），而非裸 UUID');
    ok(!/用户 [0-9a-f]{8}-/.test(todoText), '张伟待办申请人不含裸用户 UUID');
    await page.getByTestId('nav-manage').click(); await page.getByTestId('manage-page').waitFor(); await page.waitForTimeout(1200); await shot(page, '13-zhangwei-manage');
    await page.getByTestId('nav-grants').click(); await page.getByTestId('grants-page').waitFor(); await page.waitForTimeout(1000); await shot(page, '14-zhangwei-grants');
    await page.getByTestId('nav-groups').click(); await page.waitForTimeout(1000); await shot(page, '15-zhangwei-groups');
    await page.getByTestId('nav-connectors').click(); await page.waitForTimeout(1000); await shot(page, '16-zhangwei-connectors');
    await page.getByTestId('nav-audit').click(); await page.waitForTimeout(1200); await shot(page, '17-zhangwei-audit');
    ok(localErrors.length === 0, '张伟会话无控制台/页面错误: ' + localErrors.join(' | '));
    await ctx.close();
  }

  // ---------- 王强 ----------
  {
    const { ctx, page, localErrors } = await login(browser, 'wangqiang');
    const names = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(!names.includes('高管驾驶舱'), '王强看不到张伟的 hidden 项目');
    ok(!names.includes('客户成功案例库'), '王强看不到未授权的 restricted 项目');
    await shot(page, '18-wangqiang-discover');
    await page.getByTestId('nav-manage').click(); await page.getByTestId('manage-page').waitFor(); await page.waitForTimeout(1200); await shot(page, '19-wangqiang-manage');
    ok(localErrors.length === 0, '王强会话无控制台/页面错误: ' + localErrors.join(' | '));
    await ctx.close();
  }

  // ---------- 陈静 ----------
  {
    const { ctx, page, localErrors } = await login(browser, 'chenjing');
    const names = await page.locator('[data-testid="project-name"]').allTextContents();
    ok(names.includes('客户成功案例库'), '陈静通过运营分析组 view 授权可见 客户成功案例库');
    ok(!names.includes('高管驾驶舱'), '陈静看不到 hidden 项目');
    await shot(page, '20-chenjing-discover');
    await page.getByTestId('nav-todos').click(); await page.getByTestId('todos-page').waitFor(); await page.waitForTimeout(700); await shot(page, '21-chenjing-todos');
    ok(localErrors.length === 0, '陈静会话无控制台/页面错误: ' + localErrors.join(' | '));
    await ctx.close();
  }

  // ---------- 管理员 ----------
  {
    const { ctx, page, localErrors } = await login(browser, 'admin');
    ok(await page.getByTestId('admin-badge').count() === 1, '管理员页面显示管理员标记');
    await shot(page, '22-admin-discover');
    await page.getByTestId('nav-users').click(); await page.waitForTimeout(1000); await shot(page, '23-admin-users');
    await page.getByTestId('nav-groups').click(); await page.waitForTimeout(1000); await shot(page, '24-admin-groups');
    await page.getByTestId('nav-connectors').click(); await page.waitForTimeout(1000); await shot(page, '25-admin-connectors');
    await page.getByTestId('nav-audit').click(); await page.waitForTimeout(1200); await shot(page, '26-admin-audit');
    ok(localErrors.length === 0, '管理员会话无控制台/页面错误: ' + localErrors.join(' | '));
    await ctx.close();
  }

  await browser.close();
  console.log('SMOKE OK: ' + results.length + ' checks');
  for (const r of results) console.log('  - ' + r);
})().catch(async (e) => {
  console.error('SMOKE FAIL: ' + (e && e.stack ? e.stack : e));
  process.exit(1);
});
