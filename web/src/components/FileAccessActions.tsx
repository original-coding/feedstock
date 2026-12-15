// 文件行操作：按 access_status 决定展示“下载 / 申请访问 / 审批中”，由 DownloadProvider 执行下载。
import { useAuth } from '../auth/AuthProvider';
import { effectiveAccessStatus } from '../lib/format';
import type { AccessStatus, Classification } from '../types';
import { useDownload } from './DownloadProvider';
import type { ApplyTarget } from './GrantDialogs';

export interface FileAccessActionFile {
  file_id: string;
  path: string;
  classification: Classification;
  access_status?: AccessStatus;
}

export function FileAccessActions({
  file,
  ownerId,
  onApply,
}: {
  file: FileAccessActionFile;
  ownerId?: string;
  onApply: (target: ApplyTarget) => void;
}) {
  const { user } = useAuth();
  const { download, isDownloading, stage, stageLabel } = useDownload();
  const status = effectiveAccessStatus(file, user?.user_id, ownerId);
  const downloading = isDownloading(file.file_id);
  const canDownload = status === 'owner' || status === 'direct' || status === 'granted';
  const canApply = status === 'requestable';

  return (
    <div className="file-actions" data-testid={`file-actions-${file.file_id}`}>
      {canDownload ? (
        <button
          type="button"
          className="btn btn-primary btn-sm"
          disabled={downloading}
          onClick={() => void download({ file_id: file.file_id, path: file.path })}
          data-testid={`download-${file.file_id}`}
          title="通过中心 ticket 直连连接器取数，下载前校验 SHA-256"
        >
          {downloading ? `下载中…${stage ? `（${stageLabel(stage)}）` : ''}` : '下载'}
        </button>
      ) : null}
      {canApply ? (
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() =>
            onApply({
              resources: [{ type: 'file', id: file.file_id }],
              label: file.path,
              classifications: [file.classification],
              ownerId,
            })
          }
          data-testid={`apply-${file.file_id}`}
        >
          申请访问
        </button>
      ) : null}
      {status === 'pending' ? (
        <span className="muted small" data-testid={`pending-${file.file_id}`}>
          审批中，等待所有者处理
        </span>
      ) : null}
    </div>
  );
}
