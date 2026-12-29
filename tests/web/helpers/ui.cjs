'use strict';
// 浏览器交互辅助（Playwright + 真实中心/连接器）。
const { expect } = require('@playwright/test');
const env = require('./env.cjs');

async function waitIdle(page, timeout = 20000) {
  await page.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout });
}

/** 等待检索完成：URL/loading 稳定后短暂等待结果渲染。 */
async function waitSearch(page) {
  await page.waitForTimeout(320);
  await waitIdle(page);
  await page.waitForTimeout(180);
}

function isTransientNavigationError(err) {
  return /ERR_NETWORK_CHANGED|ERR_CONNECTION_RESET|ERR_CONNECTION_CLOSED|ERR_HTTP2_PROTOCOL_ERROR/.test(
    String(err && err.message ? err.message : err),
  );
}

/**
 * 页面跳转。WSL/Linux 上 Docker 等网络接口变化时 Chrome 会以 ERR_NETWORK_CHANGED 中止导航；
 * 仅对此类暂态错误重试，其余错误原样抛出。
 */
async function goto(page, url, opts = {}, attempts = 3) {
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    try {
      await page.goto(url, opts);
      return;
    } catch (err) {
      if (attempt === attempts - 1 || !isTransientNavigationError(err)) throw err;
      await page.waitForTimeout(250 * (attempt + 1));
    }
  }
}

/**
 * 等待导航到目标页面；若页面上同时出现错误提示，立即以错误结束，避免等满导航超时。
 */
async function waitForPathOrError(page, target, { errorTestIds = [], timeout = 25000 } = {}) {
  const navigation = page.waitForURL(target, { timeout });
  const errors = errorTestIds.map((id) => page.getByTestId(id).waitFor({ timeout }).then(() => id));
  navigation.catch(() => {});
  for (const p of errors) p.catch(() => {});
  const winner = await Promise.race([navigation.then(() => 'navigation'), ...errors.map((p) => p.then((id) => `error:${id}`))]);
  if (winner === 'navigation') return;
  const id = winner.slice('error:'.length);
  const message = await page.getByTestId(id).innerText().catch(() => '');
  throw new Error(`页面返回错误（${id}）：${message}`);
}

async function gotoLogin(page) {
  await goto(page, '/discover', { waitUntil: 'domcontentloaded' });
  const pathname = new URL(page.url()).pathname;
  if (pathname === '/discover') {
    await page.getByTestId('discover-page').waitFor();
    return;
  }
  if (pathname === '/change-password') {
    await page.getByTestId('forced-password-notice').waitFor();
    return;
  }
  await page.waitForURL('**/login', { timeout: 20000 });
  await page.getByTestId('login-form').waitFor();
}

async function submitLogin(page, username, password) {
  await page.getByTestId('login-username').fill(username);
  await page.getByTestId('login-password').fill(password);
  await page.getByTestId('login-submit').click();
}

/**
 * 通过登录页登录。expectForcedChange=true 时停在 /change-password。
 * 否则等待 PKCE 回调完成并进入 /discover。
 */
async function login(page, username, password, opts = {}) {
  let lastError;
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      await gotoLogin(page);
      const pathname = new URL(page.url()).pathname;
      if (opts.expectForcedChange && pathname === '/change-password') return;
      if (!opts.expectForcedChange && pathname === '/discover') return;
      if (pathname !== '/login') {
        throw new Error(`登录页状态异常：${pathname}（expectForcedChange=${Boolean(opts.expectForcedChange)}）`);
      }
      await submitLogin(page, username, password);
      if (opts.expectForcedChange) {
        await waitForPathOrError(page, '**/change-password', { errorTestIds: ['login-error'], timeout: 20000 });
        await page.getByTestId('forced-password-notice').waitFor();
      } else {
        await waitForPathOrError(page, '**/discover', { errorTestIds: ['login-error', 'oauth-error'], timeout: 25000 });
        await page.getByTestId('discover-page').waitFor();
      }
      return;
    } catch (err) {
      lastError = err;
      if (attempt === 1) throw err;
      // 可能是网络抖动导致 OAuth 回调/导航中断；重新进入页面按已登录状态或重新提交。
      await page.waitForTimeout(400);
    }
  }
  throw lastError;
}

async function fillChangePassword(page, current, next, confirm = next) {
  await page.getByTestId('current-password').fill(current);
  await page.getByTestId('new-password').fill(next);
  await page.getByTestId('confirm-password').fill(confirm);
}

async function changePasswordAndWait(page, current, next, opts = {}) {
  let lastError;
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      await fillChangePassword(page, current, next);
      await page.getByTestId('change-password-submit').click();
      await waitForPathOrError(page, '**/discover', {
        errorTestIds: ['change-password-error', 'oauth-error'],
        timeout: 25000,
      });
      await page.getByTestId('discover-page').waitFor();
      return;
    } catch (err) {
      lastError = err;
      if (attempt === 1) throw err;
      await page.waitForTimeout(400);
      await goto(page, '/discover', { waitUntil: 'domcontentloaded' });
      const pathname = new URL(page.url()).pathname;
      if (pathname === '/discover') {
        await page.getByTestId('discover-page').waitFor();
        return;
      }
      if (pathname === '/login') {
        // 改密已成功但自动重新登录的 OAuth 换取令牌被中断：用新密码正常登录一次。
        if (!opts.username) throw err;
        await login(page, opts.username, next);
        return;
      }
      if (pathname !== '/change-password') throw err;
    }
  }
  throw lastError;
}

async function clickSearch(page) {
  await page.getByTestId('search-submit').click();
  await waitSearch(page);
}

async function resetSearch(page) {
  if ((await page.getByTestId('search-reset').count()) > 0) {
    await page.getByTestId('search-reset').click();
    await page.waitForFunction(() => location.pathname === '/discover' && !location.search, null, { timeout: 15000 });
    await waitSearch(page);
  }
}

async function searchFor(page, { q, mode, projectName, pageSize, connectorId, classification, accessStatus, tag, path } = {}) {
  if (q !== undefined) await page.getByTestId('search-q').fill(q);
  if (mode !== undefined) await page.getByTestId('search-mode').selectOption(mode);
  if (projectName !== undefined) await page.getByTestId('filter-project-name').fill(projectName);
  if (pageSize !== undefined) await page.getByTestId('filter-page-size').selectOption(String(pageSize));
  if (connectorId !== undefined) await page.getByTestId('filter-connector').selectOption(connectorId || '');
  if (classification !== undefined) await page.getByTestId('filter-classification').selectOption(classification || '');
  if (accessStatus !== undefined) await page.getByTestId('filter-access-status').selectOption(accessStatus || '');
  if (tag !== undefined) await page.getByTestId('filter-tag').fill(tag);
  if (path !== undefined) await page.getByTestId('filter-path').fill(path);
  await clickSearch(page);
}

async function cards(page) {
  return page.locator('[data-testid="project-card"]').evaluateAll((els) =>
    els.map((e) => ({
      name: e.getAttribute('data-project-name'),
      id: e.getAttribute('data-project-id'),
      text: e.textContent || '',
    })),
  );
}

function card(page, projectName) {
  return page.locator(`[data-testid="project-card"][data-project-name="${projectName}"]`);
}

async function waitToast(page, text, timeout = 15000) {
  const toast = page.locator('[data-testid="toast"]').filter({ hasText: text }).first();
  await toast.waitFor({ timeout });
  return toast;
}

async function closeToasts(page) {
  for (let i = 0; i < 10; i += 1) {
    const btn = page.getByTestId('toast-close').first();
    if ((await btn.count()) === 0) break;
    try {
      await btn.click({ timeout: 1500 });
    } catch {
      break;
    }
  }
}

/** 点击确认弹窗中的确认按钮并等待关闭。 */
async function confirmDialog(page, dialogTestId, buttonTestId = 'confirm-btn') {
  const dialog = page.getByTestId(dialogTestId);
  await dialog.waitFor({ timeout: 10000 });
  await dialog.getByTestId(buttonTestId).click();
  await dialog.waitFor({ state: 'detached', timeout: 15000 });
}

/**
 * 收集页面错误（排除浏览器对预期 4xx/5xx 网络响应的 "Failed to load resource" 日志）。
 * 返回数组；断言 errors.length === 0。
 */
function trackConsole(page) {
  const errors = [];
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text();
    if (/Failed to load resource/i.test(text)) return;
    errors.push(`console: ${text}`);
  });
  page.on('pageerror', (err) => errors.push(`pageerror: ${err.message}`));
  return errors;
}

async function shot(page, name) {
  return env.shot(page, name);
}

module.exports = {
  expect,
  waitIdle,
  waitSearch,
  goto,
  gotoLogin,
  submitLogin,
  login,
  fillChangePassword,
  changePasswordAndWait,
  clickSearch,
  resetSearch,
  searchFor,
  cards,
  card,
  waitToast,
  closeToasts,
  confirmDialog,
  trackConsole,
  shot,
};
