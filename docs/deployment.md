# 部署契约

> 对应 PRD §5.2/§5.5、D2/D3、FR-12、AGENTS.md H3。本文是运营侧的必读约束，不是可选建议。

## 1. Runtime 由部署侧启动（H3 / D2）

SDK 与 CLI **从不启动 `soffice`**（`scripts/check-purego.sh` 会检查非测试生产代码无 `os/exec`）。LibreOffice 必须是同主机上已运行的 headless 实例，并监听 loopback URP 端口：

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///var/lib/lo-convert/profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

| 参数 | 必要性 |
| --- | --- |
| `--headless --norestore --nodefault --nofirststartwizard` | 无 UI、无恢复弹窗、无交互（加密文档不会挂起等待输入） |
| `-env:UserInstallation=file://...` | **独立 Profile**：避免与用户桌面实例抢同一个锁、避免组件枚举探针看到无关文档 |
| `--accept=socket,host=127.0.0.1,port=...;urp;StarOffice.ComponentContext` | URP 只绑 loopback；对外暴露等同于开放远程对象调用，必须配防火墙/网络策略 |

多 Worker：`WithEndpoints([]string{...})` 每 endpoint 一个 Worker；多实例请使用**不同端口 + 不同 Profile**（例如 2002/2003），不要复用同一 Profile。

## 2. 共享文件系统（D3）

LO 通过 `file://` URL 读写，因此 SDK 进程与 LO 进程必须：

- 位于**同一主机**（或等价的共享文件系统语义），路径双方可见且一致；
- 对源目录有读权限、对目标目录有写权限，导出临时文件与目标**同目录同 FS**（原子替换要求）；
- 源/目标路径经目录白名单解析后传入（开启白名单时，`..` 穿越与符号链接目录按解析后的绝对路径判定）。

不支持跨主机路径搬运、也不实现 LO 侧零落地流式；字节流输入由 SDK 先写入私有临时目录再交给 LO。

## 3. 临时目录与配额

| 项 | 建议 |
| --- | --- |
| `TempDir` | 独占、可写、`0700`；SDK 自建时 `Close` 自动删除。容器场景挂 tmpfs/emptyDir 并保证 SDK 与 LO 都能读 |
| `TempFileQuota` | **≥ `MaxWorkers × 典型输入大小` 并留余量**；过小会造成 hold-and-wait 背压（可 `ctx` 取消但不自愈） |
| `MaxTempFileSize` / `MaxInputSize` / `MaxOutputSize` | 按业务上限设置，防止超大输入撑爆磁盘 |
| 清理 | 所有任务路径结束即清理；部署侧仍应监控目录残留作为兜底告警 |

## 4. 健康检查、摘除与恢复（FR-08/FR-09/D2）

- 默认 10s 周期探活、5s 超时、连续 3 次失败触发重连；重连全量重建会话对象链与能力表，并通过「可接受新加载」探针（Desktop 组件计数为 0）才回池。
- 探针发现**未重启的同一 LO 仍有残留文档**时，Worker 保持摘除、不放行新任务，需**部署系统 kill-restart Runtime**；SDK 不会自行杀进程。
- 重连次数或总窗口任一耗尽 → `ErrWorkerUnavailable`，等待外部编排恢复；不会无限挂起、不会静默丢弃任务。
- 超时任务一律摘除、不默认重试（v1.0 无任务级重试）。

## 4.1 加密文档与密码（部署侧注意）

- 密码由调用方按请求提供（`Request.Password` / CLI `--password`、`--passwords`、`--password-file`），SDK 只把它作为 UNO `MediaDescriptor.Password` 传给同主机 LO，**解密发生在 LO 进程内**：SDK 不保存、不缓存、不写日志、不生成临时明文文件。
- 命令行 `--passwords` 会进入 shell history 与进程参数列表（同主机用户可见）；生产环境优先用 `--password-file`（权限 `0600`、用后清理）或由应用从密钥管理系统注入。URP 只绑 loopback，避免密码随网络外泄。
- 密码错误/缺失返回 `ENCRYPTED_DOCUMENT`，Worker 按 FR-08 保持可复用；若批量中大量任务密码错误，应检查上游密码映射而不是等待健康检查。
- 无 `InteractionHandler`：不提供交互式密码输入，也不支持运行时回调询问密码；需要动态交互的场景不在 v1.0 范围。

## 5. 责任划分（PRD §5.2）

| 层 | 负责 |
| --- | --- |
| SDK | 目录白名单、输入/输出大小上限、临时目录权限、配额背压、超时与错误分类、`Metrics()` 与结构化日志 |
| 部署侧 | 启动/重启 Runtime、端口与网络隔离、容器/OS 级内存与 CPU 限制、磁盘容量、字体集、日志采集与告警、外部编排的 kill-restart |

LibreOffice 是复杂解析引擎；处理外部上传文档时**必须**配合容器/OS 级资源隔离。流式与 spill 路径同样受白名单、大小上限与配额约束，不得被当作绕过限制的旁路。

## 6. 可观测性与日志

`WithLogger(*slog.Logger)` 注入，关键字段含 `op` / `source` / `destination` / `filter` / `duration` / `error_code`；记录加载/导出/关闭阶段耗时（也可从 `Result` 的 `LoadDuration`/`ExportDuration` 取）。底层 URP 包不直接打印日志。建议对以下事件设告警：

- `WORKER_UNAVAILABLE`、`CONNECTION`、`CLEANUP_FAILED` 持续出现；
- `Metrics().TempFilesLive` 长期非零、`BackpressureNs` 快速增长；
- `Capabilities()` 报错（能力探测失败不降级）或 Runtime 版本偏离矩阵。

## 7. 升级与兼容

- 版本矩阵、1000 次稳定性与已知边界见 [兼容性记录](compatibility.md)；**26.2.x 未验证（待 CI）**，未回填结果前不宣称兼容。
- 能力以运行时探测为准，不按版本号做业务分支；升级 LO 后先跑 `LO_TEST_ENDPOINT=... go test ./internal/engine -run TestVersionMatrix -v` 复验六步矩阵。
- 跨版本质量口径：只比较 PDF 签名/页数/大小/耗时，**不比较二进制**；渲染类指标须固定同一机器与字体集。
- 26.2 分支 EOL 后按 A3 改 26.8.x 单线或换下一稳定分支，替换策略写入兼容性记录。

## 8. 故障处置速查

| 现象 | 排查 |
| --- | --- |
| `New()` 报连接错误 | Runtime 未启动 / 端口不符 / Profile 被占用；检查 `--accept` 与 `WithEndpoint` |
| 首轮正常、随后 `WORKER_UNAVAILABLE` | LO 崩溃或残留文档；查看探针结论，必要时 kill-restart |
| `ENCRYPTED_DOCUMENT` | 加密文档且无 `InteractionHandler`，SDK 不提供交互式密码输入 |
| `IO` 但文件看起来正常 | headless 空引用（损坏/格式不识别）；M4 实测垃圾字节反会被文本回退成功导入 |
| 任务长期挂起 | 检查 `TempFileQuota` 是否小于工作集、三层超时设置、`ctx` 是否被取消 |
| `TIMEOUT` 后 Worker 不再接单 | 设计使然：一律摘除，由健康检查仲裁；重连探针要求干净 Runtime |
