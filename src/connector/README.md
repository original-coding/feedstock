# feedstock-connector

feedstock 连接器：数据源一侧的数据平面组件（TypeScript/Node，**零运行时 npm 依赖**）。
它在单个 HTTPS 端口上提供本机项目接入与一次性 ticket 取数，本地保存内容寻址原文与不可变快照清单，
并每 15 秒向中心上报心跳。

完整说明见仓库 `docs/connector.md`（打包产物内位于 `docs/connector.md`）。

## 包内容（Linux 构建产物）

```
feedstock-connector-<version>-linux-<arch>/
  bin/feedstock-connector      启动 wrapper（serve / ingest / --help / --version）
  runtime/bin/node             内置 Node 运行时（构建机当前 Node）
  dist/                        编译后的连接器代码（server.js / cli.js）
  config.example.json          示例配置
  docs/connector.md            完整文档
  README.md                    本文件
  BUILD-INFO.json              构建信息
```

## 快速开始

1. 解压 tar.gz 并准备配置（复制 `config.example.json`，填入 `connector_id`、`credential`、证书路径、
   `center_url`、`public_fetch_url` 与 `storage_dir`）。相对路径相对配置文件所在目录解析。
2. 启动服务（单端口 HTTPS，接入 + 取数）：

   ```sh
   ./bin/feedstock-connector serve --config /path/to/connector.json
   ```

   也可直接 `./runtime/bin/node ./dist/server.js --config /path/to/connector.json`。
   日志为 stdout 上的 JSON lines，不记录凭据、PAT、ticket、请求体或文件内容。
3. 在本机接入项目（PAT 建议放在环境变量，避免进入 shell 历史）：

   ```sh
   export FEEDSTOCK_PAT=fspat_...
   ./bin/feedstock-connector ingest --config /path/to/connector.json --request request.json
   ```

   `--request -` 从 stdin 读取；`--pat` 可覆盖 `FEEDSTOCK_PAT`。成功时 stdout 输出 ingest-result JSON
   （退出码 0）；失败时 stderr 输出 problem+json（退出码 1）；用法/配置错误退出码 2。
4. 取数由中心签发一次性 ticket 后，调用方直连 `POST <public_fetch_url>?file_id=<uuid>`，
   请求头 `Authorization: Bearer <ticket>`；连接器先向中心核销再流式返回完整文件。CLI 不提供取数功能。

## 开发与测试

```sh
npm install          # 仅开发依赖：typescript、@types/node、tsx
npm test             # 构建 + 全部连接器测试（本地 fake HTTPS 中心 + 临时存储，不依赖真实中心）
npm run build        # tsc -> dist/
npm run package      # 构建 + 打包 tar.gz 到 dist-package/ + 解压并端到端验证
```

测试位于 `src/connector/test/`，说明见仓库 `tests/connector/README.md`。

## 平台

打包与验证在 Linux 上完成；Windows/macOS 未验证（POSIX wrapper、文件原子重命名与权限语义需另行验证）。
