'use strict';
// Web E2E Playwright 配置：系统 Chrome（/opt/google/chrome/chrome）、真实中心 + 真实连接器。
// 通过 tests/web/run.sh 运行（负责 state、连接器、CA、HOME、产物目录与报告汇总）。
const path = require('node:path');
const env = require('./helpers/env.cjs');

const OUT = env.OUT_DIR;
const CHROME = process.env.CHROME_BIN || '/opt/google/chrome/chrome';

module.exports = {
  testDir: path.join(__dirname, 'e2e'),
  outputDir: path.join(OUT, 'playwright-artifacts'),
  fullyParallel: false,
  workers: 1,
  forbidOnly: true,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 12_000 },
  globalSetup: path.join(__dirname, 'global-setup.cjs'),
  globalTeardown: path.join(__dirname, 'global-teardown.cjs'),
  reporter: [
    ['list'],
    ['json', { outputFile: path.join(OUT, 'web-e2e-report.json') }],
    ['html', { outputFolder: path.join(OUT, 'web-e2e-html'), open: 'never' }],
  ],
  use: {
    baseURL: process.env.E2E_BASE_URL || undefined,
    ignoreHTTPSErrors: true,
    acceptDownloads: true,
    viewport: { width: 1440, height: 900 },
    locale: 'zh-CN',
    actionTimeout: 15_000,
    navigationTimeout: 25_000,
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
    video: 'off',
    launchOptions: {
      executablePath: CHROME,
      args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu', '--disable-background-networking'],
    },
  },
  projects: [{ name: 'chrome' }],
};
