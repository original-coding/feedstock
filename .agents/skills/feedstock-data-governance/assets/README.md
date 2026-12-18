# 示例接入请求

本目录是合成示例（非真实业务数据），用于验证校验脚本与请求形状，不用于真实接入。

- `ingest-request.example.json`：完整接入请求示例；`local_disk_path` 相对技能根目录。
- `example-src/`：合成源文件；请求中的 `content_hash` 是这些文件原始字节的 SHA-256。

在技能根目录运行自检：

```bash
python3 scripts/check_ingest_request.py assets/ingest-request.example.json
```

接入真实项目时，由数据/项目所属账户重新选择文件、重写描述符并为最终源文件重新计算 hash；不要保留示例或测试标记。规范见仓库 `docs/data-governance.md`（打包内为 `references/data-governance.md`）。
