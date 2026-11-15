# 架构

> 对应 PRD §5.5「架构」；规格见 `docs/spec/spec-001~003`。本文描述 v1.0 已实现的结构，不写未来计划。

## 1. 四层包结构

```
cmd/lo-convert/    CLI：仅组装 converter.Options，不含协议逻辑
      │
converter/         公共 SDK：Options/Request/Result/Error/Metrics、
      │            Convert 生命周期、能力查询、安全限制、批量、流式、
      │            临时文件配额、输出校验与原子落盘
      ├── pool/    Worker 状态机、健康检查、失效隔离、singleflight 重连
      │     │
      │     └── uno/   UNO 会话、对象/接口查询、Filter 解析、能力快照、
      │                桌面组件探针、Runtime 配置读取、FileURL
      │                 │
      │                 └── urp/  URP 连接/握手、消息帧、类型注册表、编解码
      └── (直接使用 uno 的公开底层类型，如 PropertyValueOf)
```

依赖方向单向：`cmd → converter → {pool, uno} → urp`。**公共 API 不暴露 UNO 引用**（AGENTS.md）：`converter` 的 `Capabilities`/`RuntimeInfo`/`FilterView` 都是自有的视图类型，`uno.Object`、`urp.Any` 等只出现在 `uno/urp` 包与内部实现里。

| 包 | 拥有的职责 | 明确不做 |
| --- | --- | --- |
| `urp` | TCP 连接、握手、消息头/回复、类型描述与编解码 | 不懂业务语义、不打日志 |
| `uno` | 会话对象链、接口/方法表、能力快照、Filter 解析、URL | 不做任务调度、不落盘业务输出 |
| `pool` | 每 endpoint 一个 Worker、Acquire/Release、健康探针、重连 | 不组装转换请求 |
| `converter` | 完整任务生命周期、错误分类、批量/流式、资源与安全 | 不直接写 URP 字节流 |
| `cmd` | 参数解析、退出码 | 不重复实现批量/流式管道 |

## 2. 转换生命周期（FR-03，`converter/task.go`）

```
1  validateRequest   Format/Filter 规则、路径/流互斥、目录白名单、大小上限（URP 前拒绝）
2  stage             字节流输入写入 0700 私有临时目录（配额分块预留 + 背压）
3  Acquire           从 pool 租借 Worker（健康/重连状态感知）
4  绑定能力快照      任务绑定发起时快照，运行中不随刷新变化
5  exportTemp        目标同目录同 FS 创建 0600 临时输出
6  Load              Desktop.loadComponentFromURL（Hidden/ReadOnly/禁宏/禁更新）
7  Filter 解析       先取加载文档的 services，再按 Format/FilterName 解析 EXPORT Filter
8  Export            XStorable.storeToURL（FilterName + Overwrite=true）
9  Close             XCloseable.close(false)，CloseVetoException 有限重试 3 次
10 validateOutput    静态签名表（PDF `%PDF-`、OOXML/ODF `PK\x03\x04`）；未注册格式降级存在+非空
11 finalizeOutput    原子替换目标文件，或流式写入 DestinationWriter
12 success           释放 Worker、清理 staged 输入与临时输出（失败路径同样清理）
```

任何失败都返回 `*converter.Error`（`Op` + `Code` + `Source` + 保留 cause 的错误链），并按原因决定是否摘除 Worker：导出失败且输出目录不可写属可复用失败（回 idle），超时/断链/close veto 一律摘除，交给健康检查仲裁。

## 3. Worker 状态机与重连（FR-08/FR-09）

```
        Acquire                Release(reusable)
 idle ──────────→ busy ────────────────────────→ idle
  ↑                 │ Release(!reusable)
  │                 ▼
  │             unhealthy（摘除，不接新任务）
  │      健康检查探针：通过 → idle；连续 3 次失败
  │                 ▼
  │   reconnecting（singleflight，A7 退避策略）
  │      成功 + 「可接受新加载」探针通过 → idle（重建会话对象链 + 能力表）
  │      探针失败（残留文档）→ 保持 unhealthy，交部署系统 kill-restart
  │      次数/窗口任一耗尽 → removed（ErrWorkerUnavailable）
  └────────────────────────────────────────────
```

- 默认健康检查：10s 周期 / 5s 超时 / 3 次失败；默认重连 `MaxAttempts=3, InitialInterval=200ms, BackoffFactor=2, MaxInterval=5s, TotalWindow=30s`。
- 「可接受新加载」探针通过 `XDesktop.getComponents()` 的 `XEnumeration` 计数必须为 0，识别超时残留或 close veto 泄漏的文档。
- 重连由健康检查统一触发（Acquire 等待结果，不自行重连），singleflight 避免并发重连风暴。
- **v1.0 不启用任务级重试**（FR-13）；等待任务只有三种结局：重连后完成、显式错误、`ctx` 取消收敛。

## 4. 能力快照（FR-04 / FR-14 / AC-022）

- `uno.DiscoverCapabilities` 从 `FilterFactory`（`getElementNames` / `getByName`）取 Filter 属性，再用 `TypeDetection` 关联出扩展名，构造**不可变快照**；访问器深拷贝，防止调用方篡改。
- 属性只取官方 IDL 列出的字段（`Name`/`UIName`/`DocumentService`/`Type`/`Flags` 等），**不虚构** `Extensions` 等运行时不存在的属性。
- 探测失败或返回空集 → 明确报错，不进入降级态（AC-023）。
- 刷新只在显式 `RefreshCapabilities()` 或重连成功后发生；任务绑定发起时的快照。
- `Format` 匹配走规范化精确匹配（大小写/前导点/空白），歧义返回 `ErrAmbiguousFilter` 并列出候选；显式 `FilterName` 优先。
- `RuntimeInfo` 读 `/org.openoffice.Setup/Product` 的 `ooName` / `ooSetupVersionAboutBox`；**BuildID 恒空**（无稳定远程 UNO 来源）。

## 5. 错误分类（FR-07 / A13）

`converter.Error{Op, Code, Source, Err}` 与 13 个哨兵 1:1（`CodeInternal` 无业务哨兵）；底层 `uno` 哨兵、`urp` 异常、`*net.OpError` / `*os.PathError`、`ctx` 超时按固定优先级映射。用 `errors.Is` 判断，`Error()` 保留完整 cause 链。完整映射表见 [SDK 开发指南](sdk-guide.md#错误码)。

## 6. 关键设计约束

- **H2/H3**：纯 Go、cgo-free；SDK/CLI 从不启动 `soffice`（`scripts/check-purego.sh` 检查非测试代码无 `os/exec`）。
- **D3/D5**：LO 只接受 `file://` URL，字节流输入必须先 staging；「流式」指调用方数据与结果逐项产出，**不等于 LO 内部零落地**。
- **A5**：零第三方依赖（含测试），只用标准库 `testing`。
- **FR-15**：`log/slog` 由 `WithLogger` 注入，关键字段含 `op/source/destination/filter/duration/error_code`；底层协议包不直接打印日志。
- **FR-12**：SDK 提供限制开关，部署侧负责容器/OS 级资源隔离（见 [部署契约](deployment.md)）。

## 7. 决策索引

实现决策与实测记录的完整流水见 `docs/decisions-and-open-questions.md` §5（M0）、§6（M2~M5）；协议层细节见 [URP 协议与 UNO 类型](protocol.md)，性能与资源数据见 [AC-030 基准报告](reports/m4-bench-report.md)。
