# 示例接入请求

本目录是合成示例（非真实业务数据），用于验证校验脚本与请求形状，不用于真实接入。

- `ingest-request.example.json`：完整接入请求示例；其中 `local_disk_path` 为相对技能根目录的路径，仅便于在技能根目录自检。
- `example-src/`：合成源文件；请求中的 `content_hash` 是这些文件原始字节的 SHA-256。

在技能根目录运行自检：

```bash
python3 scripts/check_ingest_request.py assets/ingest-request.example.json
```

真实接入时，由数据/项目所属账户重新选择文件、重写描述符并为最终源文件重新计算 hash，并使用连接器主机上的可读 `local_disk_path`（独立包/Windows 使用绝对路径；容器安装形态按当前工作目录解析相对路径，并把宿主普通可读文件复制到任务临时目录、改写请求后提交）；不要保留示例或测试标记。规范见仓库 `docs/data-governance.md`（打包内为 `references/data-governance.md`）。
