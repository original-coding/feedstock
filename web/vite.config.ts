import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 生产构建由中心同源静态服务（base: '/'）。开发时可用 VITE_DEV_CENTER 指向中心；
// 注意：OAuth 的 redirect_uri 固定为 WEB_ORIGIN + '/oauth/callback'，本地 dev server 只有在
// 中心 WEB_ORIGIN 指向 dev server 时才能完成 PKCE 登录（见 docs/web.md）。
const devCenter = process.env.VITE_DEV_CENTER;

export default defineConfig({
  base: '/',
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: devCenter
      ? {
          '/api': {
            target: devCenter,
            changeOrigin: true,
            secure: false,
          },
        }
      : undefined,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2022',
    sourcemap: false,
  },
});
