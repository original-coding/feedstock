// 下载编排：中心签发 ticket → 浏览器直连连接器 → SHA-256 校验 → 保存；结果以 toast 展示。
import { createContext, useCallback, useContext, useMemo, useRef, useState, type ReactNode } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { downloadFile, type DownloadOutcome, type DownloadStage } from '../lib/download';
import { useToast } from './Toast';

interface DownloadTarget {
  file_id: string;
  path?: string;
}

interface DownloadContextValue {
  download: (target: DownloadTarget) => Promise<DownloadOutcome | null>;
  activeFileId: string | null;
  stage: DownloadStage | null;
  isDownloading: (fileId: string) => boolean;
  lastResult: { fileId: string; outcome: DownloadOutcome } | null;
  stageLabel: (stage: DownloadStage | null) => string;
}

const DownloadContext = createContext<DownloadContextValue | null>(null);

const STAGE_LABELS: Record<DownloadStage, string> = {
  ticket: '申请取数凭证',
  connector: '直连连接器取数',
  verify: 'SHA-256 校验',
  save: '保存文件',
};

export function DownloadProvider({ children }: { children: ReactNode }) {
  const { api } = useAuth();
  const { notify } = useToast();
  const [activeFileId, setActiveFileId] = useState<string | null>(null);
  const [stage, setStage] = useState<DownloadStage | null>(null);
  const [lastResult, setLastResult] = useState<{ fileId: string; outcome: DownloadOutcome } | null>(null);
  const activeRef = useRef<string | null>(null);

  const stageLabel = useCallback((s: DownloadStage | null) => (s ? STAGE_LABELS[s] : ''), []);

  const download = useCallback(
    async (target: DownloadTarget): Promise<DownloadOutcome | null> => {
      if (!target?.file_id) return null;
      if (activeRef.current) {
        if (activeRef.current === target.file_id) return null;
        notify('已有下载任务进行中，请稍候再试', 'info');
        return null;
      }
      activeRef.current = target.file_id;
      setActiveFileId(target.file_id);
      setStage('ticket');
      let outcome: DownloadOutcome;
      try {
        outcome = await downloadFile(target.file_id, {
          fileNameHint: target.path,
          requestTicket: (fileId) => api.requestFetchTicket(fileId),
          onStage: (s) => setStage(s),
        });
      } catch (err) {
        outcome = {
          ok: false,
          stage: 'ticket',
          message: err instanceof Error ? err.message : '下载失败，请稍后重试',
        };
      } finally {
        activeRef.current = null;
        setActiveFileId(null);
        setStage(null);
      }
      setLastResult({ fileId: target.file_id, outcome });
      if (outcome.ok) {
        notify(`下载完成：${outcome.filename}（SHA-256 校验通过）`, 'success', { persist: true });
      } else {
        notify(
          `下载失败（${STAGE_LABELS[outcome.stage]}）：${outcome.message}${outcome.code ? ` [${outcome.code}]` : ''}`,
          'error',
          { persist: true },
        );
      }
      return outcome;
    },
    [api, notify],
  );

  const value = useMemo<DownloadContextValue>(
    () => ({
      download,
      activeFileId,
      stage,
      isDownloading: (fileId: string) => activeFileId === fileId,
      lastResult,
      stageLabel,
    }),
    [download, activeFileId, stage, lastResult, stageLabel],
  );

  return <DownloadContext.Provider value={value}>{children}</DownloadContext.Provider>;
}

export function useDownload(): DownloadContextValue {
  const ctx = useContext(DownloadContext);
  if (!ctx) throw new Error('useDownload must be used within DownloadProvider');
  return ctx;
}
