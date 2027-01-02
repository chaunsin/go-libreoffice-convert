# go v1.0 统一技术设计文档

> 版本：v1.0  
> 项目：go-libreoffice-convert  
> 语言：Go  
> 运行环境：LibreOffice  
> 技术路线：Pure Go / No CGO / UNO/URP  
> 设计目标：提供本地托管和远程连接两种运行模式的文档转换 SDK。
>
> **状态注记（2026-12-15）**：后期决策 D14、D16、D19 及 2026-12-12 首发范围扩展（`decisions-and-open-questions.md` §6.30 / `spec-006-v1.0-release-readiness.md` §12）修订了本文部分内容；当前权威实现视图见 `docs/architecture.md`、`docs/sdk-guide.md`、`docs/compatibility.md` 与 `docs/spec/spec-006-v1.0-release-readiness.md` §12。各节既有注记与历史原文保留。

---

# 1. 项目概述

## 1.1 项目定位

go-libreoffice-convert 是一个基于 Go 语言实现的 LibreOffice 文档转换 SDK。

通过纯 Go 实现 UNO/URP 协议客户端，直接连接 LibreOffice，使用 UNO API 完成文档加载、格式转换、导出和资源管理。

项目不依赖 CGO、C/C++ 绑定、Python、pyuno 或 Java 运行时，也不通过 LibreOffice 命令行转换参数包装实现文档转换。

## 1.2 核心目标

1. 使用 Go 实现 UNO/URP 客户端。
2. 完全禁用 CGO。
3. 使用 UNO API 实现文档转换。
4. 支持 Standalone 和 Remote 两种运行模式。
5. Standalone 自动探测、启动和管理 LibreOffice 进程。
6. Remote 通过 SSH 安全隧道连接远程 LibreOffice。
7. 采用 Transport 接口抽象底层通信方式。
8. UNO Bridge 只依赖标准库 `net.Conn`。
9. 支持单实例和多实例 Worker Pool。
10. 支持不同 LibreOffice 版本的能力检测和 Filter 适配。

## 1.3 已确定的技术决策

| 设计项 | 最终决定 |
| --- | --- |
| 开发语言 | Go |
| 最低 Go 版本 | 1.26 |
| CGO | 禁止 |
| LibreOffice 安装管理 | 只探测、启动和管理已有安装，不负责下载安装包 |
| 默认运行模式 | Standalone |
| Standalone 默认实例 | 1 |
| Standalone 多实例 | 支持配置 |
| Remote | v1.0 实现 |
| Remote 安全连接 | SSH 隧道 |
| SSH 认证 | SSH 公钥认证 |
| SSH 服务端身份验证 | known_hosts 主机密钥验证 |
| UNO 通信 | 纯 Go UNO/URP |
| UNO Bridge 输入 | `net.Conn` |
| Transport 抽象 | `DialContext` |
| 默认本地通信 | TCP Loopback |
| 默认远程通信 | SSH TCP Forwarding |
| 单 Worker 并发 | 1 |
| Worker 调度 | 有界队列 |
| Profile | 每个本地 Worker 独立 |
| 文档转换 | UNO API |
| Filter | 运行时发现 |
| 自动下载安装 LibreOffice | 不支持；Standalone 只发现并管理本机已有安装 |

## 1.4 非目标

v1.0 不实现：

- LibreOffice 自动安装和更新。
- 完整 UNO API 绑定。
- Office 文档内容编辑。
- PDF 编辑、合并、拆分。
- OCR。
- Python、Java、C/C++ 运行时依赖。
- `soffice --convert-to` 命令行转换。
- HTTPS 文档转换服务。
- 多租户 SaaS 管理平台。
- SDK 内置 VPN 客户端。
- SSH 服务端实现。

---

# 2. 总体架构

## 2.1 架构分层

采用分层架构，核心模块为：

1. Public API：对外转换接口。
2. Conversion Engine：文档转换编排。
3. Worker Pool：任务调度和并发管理。
4. Runtime：Standalone 和 Remote 生命周期管理。
5. Transport：底层连接建立。
6. UNO Bridge：UNO 远程调用客户端。
7. URP Protocol：通信协议实现。
8. UNO Type System：UNO 类型系统映射。

## 2.2 总体架构图

```mermaid
flowchart TB
    A["Go Application"] --> B["Public API"]
    B --> C["Conversion Engine"]
    C --> D["Worker Pool"]
    D --> E["Runtime Factory"]

    E --> F["Standalone Runtime"]
    E --> G["Remote Runtime"]

    F --> H["Process Manager"]
    F --> I["Profile Manager"]
    F --> J["Local Worker"]

    G --> K["SSH / Remote Worker"]
    G --> L["Endpoint Manager"]

    J --> M["Transport Interface"]
    K --> M

    M --> N["TCP Transport"]
    M --> O["SSH Transport"]
    M --> P["Custom Transport"]

    N --> Q["net.Conn"]
    O --> Q
    P --> Q

    Q --> R["UNO Bridge"]
    R --> S["URP Protocol"]
    S --> T["UNO Type System"]
    T --> U["LibreOffice"]
```

## 2.3 最重要的架构约束

**UNO Bridge 不允许感知底层 Transport 的实现。**

UNO Bridge 只负责：

- 读取 `net.Conn`。
- 写入 `net.Conn`。
- URP 握手。
- 消息编解码。
- 请求与响应关联。
- UNO 对象代理。
- UNO 类型转换。
- 连接生命周期管理。

UNO Bridge 不负责：

- 创建 TCP 连接。
- SSH 握手。
- SSH 用户认证。
- SSH 私钥解析。
- known_hosts 校验。
- TLS 证书管理。
- VPN 连接。
- 代理连接。
- 远程 Endpoint 发现。

连接的建立由 Runtime 和 Transport 负责。

---

# 3. Transport 抽象设计

## 3.1 设计原则

Transport 是 go-libreoffice-convert 的底层通信抽象。

其核心职责只有一个：

**根据给定的连接目标建立通信，并返回一个符合 Go 标准 `net.Conn` 接口的连接对象。**

UNO Bridge 不需要知道这个连接是通过什么方式建立的。

例如：

```text
Standalone:
TCP Dialer
    |
    v
net.Conn
    |
    v
UNO Bridge

Remote:
SSH Transport
    |
    v
SSH TCP Forwarding
    |
    v
net.Conn
    |
    v
UNO Bridge
```

未来如果增加 TLS、VPN 或其他连接方式，也不需要修改 UNO Bridge。

## 3.2 Transport 接口定义

建议将 Transport 放在独立的公开 Package 中：

```text
go-libreoffice-convert/
├── transport/
│   ├── transport.go
│   ├── tcp.go
│   ├── ssh.go
│   └── errors.go
```

接口：

```go
package transport

import (
    "context"
    "net"
)

type Transport interface {
    DialContext(
        ctx context.Context,
        network string,
        address string,
    ) (net.Conn, error)
}
```

接口只定义连接建立能力。

不增加 SSH、TLS、认证、证书等协议相关方法。

## 3.3 Transport 实现规范

### TCPTransport

```go
package transport

import (
    "context"
    "net"
)

type TCPTransport struct {
    Dialer *net.Dialer
}

func NewTCP() *TCPTransport {
    return &TCPTransport{
        Dialer: &net.Dialer{},
    }
}

func (t *TCPTransport) DialContext(
    ctx context.Context,
    network string,
    address string,
) (net.Conn, error) {
    return t.Dialer.DialContext(
        ctx,
        network,
        address,
    )
}
```

职责：

- 使用标准库创建 TCP 连接。
- 遵循 Context 超时与取消。
- 返回原始 `net.Conn`。

使用范围：

- Standalone 本机连接。
- 显式配置的可信网络连接。
- VPN 内部网络连接。

### SSHTransport

SSHTransport 负责建立 SSH 隧道。

对 UNO Bridge 来说，它最终同样只返回 `net.Conn`。

SSHTransport 内部实现：

```text
DialContext(ctx, network, target)
             |
             v
连接 SSH Server
             |
             v
SSH 握手
             |
             v
验证服务端 Host Key
             |
             v
SSH 公钥认证
             |
             v
建立 direct-tcpip Channel
             |
             v
连接远端 UNO Endpoint
             |
             v
返回 net.Conn
```

SSHTransport 的结果必须满足：

- 可以正常 Read。
- 可以正常 Write。
- 支持 Close。
- 支持 Deadline。
- 支持 SetReadDeadline。
- 支持 SetWriteDeadline。
- 正确传播底层连接错误。

## 3.4 Transport 的资源所有权

v1.0 规定：

**每个 Worker 独占一个 Transport 返回的连接。**

连接的所有权交给 UNO Client。

UNO Client 关闭连接时，必须确保 Transport 创建的底层资源同时释放。

对于 SSHTransport：

```text
SSHTransport.DialContext()
         |
         +-- SSH TCP Connection
         |
         +-- SSH Client
         |
         +-- SSH Forwarded Channel
                    |
                    v
                 net.Conn
                    |
                    v
                UNO Client
```

SSH 返回的 `net.Conn` 应使用内部包装器：

```go
type managedConn struct {
    net.Conn

    sshClient *ssh.Client

    closeOnce sync.Once

    closeErr error
}
```

关闭时：

1. 关闭 SSH Forwarded Channel。
2. 关闭 SSH Client。
3. 释放底层 TCP 连接。
4. 确保重复 Close 不会产生资源问题。

第一版采用每个 Worker 独立 SSH 会话，不采用多个 Worker 共用一个 SSH 会话的连接池模式。

这样可以让 SSH 和 UNO 连接的生命周期一一对应，简化异常恢复和资源所有权管理。

未来如需 SSH 连接复用，可以在 Transport 内部扩展连接池，但不能将 SSH 对象暴露给 UNO Bridge。

## 3.5 Transport 错误边界

Transport 负责返回连接层错误。

UNO Bridge 负责返回协议层错误。

例如：

| 错误 | 归属 |
| --- | --- |
| TCP 连接失败 | Transport |
| SSH 握手失败 | Transport |
| SSH 公钥认证失败 | Transport |
| SSH Host Key 校验失败 | Transport |
| SSH Forwarding 被拒绝 | Transport |
| URP 握手失败 | UNO Bridge |
| URP 消息解析失败 | URP |
| UNO 对象引用错误 | UNO |
| 文档加载失败 | Conversion Engine |
| 文档导出失败 | Conversion Engine |

错误需要包装并保留原始原因，不得在 Transport 内将所有错误都转换为普通字符串。

---

# 4. Remote SSH 安全架构

## 4.1 安全目标

Remote 模式可能通过互联网连接远程 LibreOffice，因此必须使用 SSH 隧道保护通信。

v1.0 的安全原则：

1. 不直接暴露 UNO Socket 到公网。
2. LibreOffice 默认只监听 `127.0.0.1`。
3. 公网只开放 SSH 服务端口。
4. 使用 SSH 公钥认证。
5. 必须校验 SSH Server Host Key。
6. 不允许使用忽略 Host Key 的方式。
7. 限制 SSH 账号的转发目标。
8. SSH 通道断开后重新建立连接。
9. SSH 凭据不能写入普通日志。
10. SSH 认证失败不得降级为明文 TCP。

## 4.2 Remote 通信架构

```mermaid
flowchart TB
    A["Go Application"] --> B["Remote Runtime"]
    B --> C["Worker"]
    C --> D["SSHTransport"]

    D --> E["SSH TCP Connection"]
    E --> F["SSH Authentication"]
    F --> G["SSH TCP Forwarding"]

    G --> H["Internet / Encrypted SSH Tunnel"]
    H --> I["Remote SSH Server"]

    I --> J["127.0.0.1:20001"]
    I --> K["127.0.0.1:20002"]

    J --> L["LibreOffice Worker 1"]
    K --> M["LibreOffice Worker 2"]

    G --> N["net.Conn"]
    N --> O["UNO Bridge"]
```

这里的安全边界：

- SSH 负责连接建立、服务端身份验证和客户端身份认证。
- SSH 负责通信加密和完整性保护。
- UNO Bridge 负责 UNO/URP 通信。
- LibreOffice UNO 端口不允许被公网直接访问。

## 4.3 SSH 配置

建议：

```go
package transport

type SSHConfig struct {
    Address string

    User string

    PrivateKeyPath string

    PrivateKeyPassphrase []byte

    KnownHostsPath string

    ConnectTimeout time.Duration

    HandshakeTimeout time.Duration

    KeepAliveInterval time.Duration
}
```

字段说明：

| 配置 | 说明 |
| --- | --- |
| Address | SSH 服务端地址，例如 `lo.example.com:22` |
| User | SSH 专用账号 |
| PrivateKeyPath | SSH 私钥路径 |
| PrivateKeyPassphrase | 加密私钥的解密口令，可选 |
| KnownHostsPath | known_hosts 文件 |
| ConnectTimeout | TCP 建立超时 |
| HandshakeTimeout | SSH 握手和认证超时 |
| KeepAliveInterval | SSH 保活间隔 |

SSH v1.0 默认采用私钥认证，不提供明文密码认证。

未来可以增加 SSH Agent、硬件密钥等认证方式。

## 4.4 Host Key 校验

必须使用 SSH Host Key 校验。

建议使用：

```go
knownhosts.New(knownHostsPath)
```

构建 HostKeyCallback。

禁止：

```go
ssh.InsecureIgnoreHostKey()
```

生产环境不能忽略远程服务器的 Host Key。

客户端第一次连接时，需要通过可信渠道确认 SSH Server Host Key，并写入 known_hosts。

如果服务器 Host Key 发生变化：

- 停止连接。
- 返回 Host Key 校验失败。
- 不允许自动接受新密钥。
- 由运维人员确认变更后更新 known_hosts。

## 4.5 SSH 服务端配置

建议为 go-libreoffice-convert 创建独立 SSH 用户，例如：

```text
go-libreoffice-convert
```

该用户只用于 SSH TCP Forwarding。

建议的 sshd 配置示例：

```text
Match User go-libreoffice-convert
    PubkeyAuthentication yes
    PasswordAuthentication no
    AuthenticationMethods publickey

    AllowTcpForwarding local

    PermitOpen 127.0.0.1:20001 127.0.0.1:20002

    AllowAgentForwarding no
    X11Forwarding no
    PermitTTY no
```

还应结合 authorized_keys 访问限制和强制命令策略，限制交互式 Shell 和其他不必要的功能。

注意：`PermitOpen` 必须与实际 Endpoint 配置一致。

如果需要扩展到其他实例端口，运维必须同步调整允许转发的目标。

OpenSSH 官方文档：

- `AllowTcpForwarding`：限制 TCP Forwarding 类型。
- `PermitOpen`：限制允许连接的目标主机与端口。

## 4.6 防火墙规则

建议：

```text
公网入口：
    SSH TCP/22      ALLOW

公网入口：
    UNO TCP/20001   DENY
    UNO TCP/20002   DENY

本机：
    127.0.0.1:20001 ALLOW
    127.0.0.1:20002 ALLOW
```

如果 SSH 服务端和 LibreOffice 不在同一台机器，目标地址应使用 SSH Server 可以访问的内网地址，并通过防火墙仅允许 SSH Server 访问 UNO 端口。

## 4.7 Remote 文件路径说明

SSH TCP Forwarding 只转发 UNO 通信，不自动传输文件。

因此：

```text
Go Application:
    /data/report.docx

Remote LibreOffice:
    /data/report.docx
```

这两个路径不一定指向同一个文件。

v1.0 要求：

- 输入文件必须能够被远程 LibreOffice 访问。
- 输出目录必须对远程 LibreOffice 可写。
- Go SDK 不自动复制文件。
- 用户可以使用共享目录、提前上传或其他文件分发机制。

未来可以增加 SFTP 或对象存储传输模块，但不能将其混入 UNO Bridge。

---

# 5. UNO Bridge 设计

## 5.1 核心原则

UNO Bridge 是一个纯 Go UNO/URP 客户端。

它只接受已经建立的 `net.Conn`。

建议构造方式：

```go
type Client struct {
    conn net.Conn
}

func NewClient(conn net.Conn) (*Client, error)
```

不提供：

```go
NewClientWithSSH(...)
NewClientWithTLS(...)
NewClientWithVPN(...)
```

UNO Bridge 不应该依赖 `transport` Package。

## 5.2 依赖方向

```text
Runtime
   |
   v
Transport
   |
   v
net.Conn
   |
   v
UNO Bridge
   |
   v
URP Protocol
   |
   v
UNO Type System
```

禁止反向依赖：

```text
UNO Bridge --> SSHTransport
UNO Bridge --> TCPTransport
UNO Bridge --> TLS
```

## 5.3 连接所有权

调用：

```go
client, err := uno.NewClient(conn)
```

成功后，UNO Client 接管连接所有权。

当执行：

```go
client.Close()
```

必须关闭传入的 `net.Conn`。

如果构造失败，则必须由构造函数明确约定是否接管连接，建议统一规定：构造函数失败时由调用者负责关闭，成功后由 UNO Client 负责关闭。

## 5.4 UNO/URP 能力

v1.0 最小实现：

- URP Handshake。
- ComponentContext 获取。
- ServiceManager。
- Remote Object Reference。
- Request/Response。
- Any。
- Sequence。
- Struct。
- Enum。
- Interface。
- Exception。
- XComponentLoader。
- XStorable。
- XCloseable。
- XComponent。
- XPropertySet。
- XNameAccess。

必须参考官方 UNO IDL 和 URP 协议规范。

不得用普通 JSON RPC、HTTP RPC 或自定义二进制 RPC 替代 UNO/URP。

---

# 6. Standalone Runtime

## 6.1 设计目标

Standalone 是默认运行模式。

SDK 自动完成：

1. LibreOffice 安装探测。
2. 版本探测。
3. 运行时目录创建。
4. Profile 创建。
5. Endpoint 分配。
6. 子进程启动。
7. Transport 建立。
8. UNO 初始化。
9. Worker 注册。
10. 故障恢复。
11. 优雅关闭。

**进程监督与恢复协同（A1/B1）**：Standalone 的监督循环（`supervise`）把一次进程损失视为一次恢复事件，并与 Worker Pool 的重连预算解耦：

- **A1 监督退避重试与预算**：意外退出后，每次重启尝试前先等待 `RestartBackoff`（默认 1s，≤0 归一化为 1s，可被 `Close` 立即打断，含首次尝试前的退避）。单次 `startProcess` 失败（尚未产出进程）或 `waitReady`（`StartupTimeout` 默认 30s）未就绪只消耗 1 次尝试额度，`waitReady` 未就绪的新启动进程先 `stop` 清理；只要累计意外退出尝试次数 `w.restarts < RestartLimit`（默认 3，≤0 归一化为 3，0 不表示禁用）且未 `Close` 就继续退避重试，`w.restarts` 在成功恢复后不清零。新进程只有在 `waitReady` 通过后才在 `r.mu` 下替换 `w.proc` 发布。累计预算耗尽时打 `"standalone: restart limit reached, worker stays down"` 错误日志并退出 `supervise`，此后不再拉起该进程（`w.proc` 保留旧的死进程）。计划内 RSS 回收不消耗也不检查 `w.restarts` 累计额度，且**单次 RSS 事件只做 1 次重启尝试**（失败即把包装后的真实原因 `standalone: RSS restart failed: ...` 发给 `req.done` 并返回非 nil，不再多轮重试、不打 `restart limit` 日志，使单事件墙钟上界收敛为一次重启周期而非 `RestartLimit` 个周期）。`w.recycling` 的类型为 `*recycleRequest`（含不可变 `canceled <-chan struct{}`（即 `reqCtx.Done()`）、容量 1 的 `done` channel（只发送一次最终结果且从不 close）与 `cancelErr func() error`（即 `restartCtx.Err`，用于在取消时保留 `context.DeadlineExceeded` 等真实原因））：**登记延后到 action 真正执行时**在 `r.mu` 内完成（采样阶段不预写 `w.recycling`，action 若因并发重连抢先而未被调用，不会残留非 nil `w.recycling` 卡死该进程后续 RSS 回收）。action 执行时在锁内检查 `r.closing`、重复回收（返回错误，不清理他人标记）以及 `w.proc != current` 或 `current.done` 已关闭——若进程在采样后已自行退出/被替换，action 不重复 `stop` 也不挂接 `req.done`，直接复用 `WaitProcessReady(restartCtx, addr)` 等普通监督的就绪进程返回；正常路径登记 `req` 后 `current.stop`：`current.stop` 失败直接返回该错误并保留 `w.recycling`，`current.stop` 成功同样保留 `w.recycling` 并 `select` 等 `restartCtx.Done()` / `r.stopCh` / `req.done`（`r.closing` 与 `<-r.stopCh` 分支返回 `errRuntimeClosed`，仅 `<-r.stopCh` 分支调用 `clearRecycling` 清理，因为 Runtime 正在关闭不会再有关联监督认领）。登记后的标记由 `supervise` 醒来认领时在锁内清空：无论进程是迟到退出（`stop` 失败）还是已被停掉（`stop` 成功、`restartCtx` 随后取消/超时），`recoverWorker` 都会因 `req.canceled` 已关闭而按取消退出监督，不会把这次计划内回收当成意外崩溃去重启（`w.restarts` 不变），避免在 Pool 已将 Worker 置 `removed` 后养出无人使用的进程。`recoverWorker` 用 `context.WithCancel(ctx)` 派生独立 `eventCtx`，启动时先同步检查 `req.canceled` 是否已关闭（已关闭立即 `cancel()`，不等桥接 goroutine 调度）再接一个随 `defer cancel()` 保证退出的桥接 goroutine（`select` `req.canceled` / `eventCtx.Done()`）联动取消（`req.canceled` 来自 `reqCtx = context.WithCancel(restartCtx)` 且发布前即固定，action 所有退出路径 `defer reqCancel()` 关闭它）：取消 `restartCtx` 或 action 提前失败退出会立即打断退避和 `waitReady`、清理未就绪候选进程，且 `restartWorker` 发布新进程前检查 `r.closing || ctx.Err() != nil` 避免取消后发布；唯一物理残余是 `process.stop` 不接收 ctx，若取消恰逢同步 `stop` 进行最多等本次 `stop` 返回。取消结果保留原因：`recoverWorker` 循环头检测到 `r.closing` 与 action 入口/`<-r.stopCh` 分支报 `errRuntimeClosed`，`restartCtx` 取消经 `cancelOutcome` 保留自身错误（`context.Canceled` 或 `context.DeadlineExceeded`），action 提前退出（如 `current.stop` 失败）或 Runtime 关闭打断 `restartWorker` 映射为 `context.Canceled`；`restartWorker` 发布成功（返回 nil）后以发布为准——即使取消随后到达也视为恢复成功并继续监督新进程（不退出监督而留下无人看护的存活进程）。RSS 最终失败或取消后 `recoverWorker` 返回非 nil，`supervise` 照旧退出（defer 置 `w.supervising=false` 并广播，契约不变）；Pool 在非关闭状态（自身 `ctx.Err() == nil`）收到 RSS 失败会 `failReconnect` 把 Worker 置 `removed`（正常 `Converter.Close` 先关 Pool 再关 Runtime，Pool 因 `ctx.Err() != nil` 不误调 `failReconnect`）。已知残留：RSS 计划内路径（`restart != nil`）成功后不调用 `ProcessReady`，若新进程在随后重连拨号窗口（默认约 0.6s）内再次退出，监督需等 `RestartBackoff` 才重拉，Pool 仍可能耗尽拨号把 Worker 置 `removed`。
- **B1 非 RSS 重连的进程就绪门控与循环内复查**：Pool 的非 RSS 重连（`reconnect(w, nil)`，由意外断连 `Drain` 后探针失败、健康检查连续失败、连接级回收触发）在进入 `ReconnectPolicy` 的 `MaxAttempts`（含首次立即拨号在内的总 dial 次数）和 `TotalWindow` 计时之前，先调用一次内部钩子 `ProcessReady`（由 `convert.go` 在 Runtime 为 `*standalone.Runtime` 时注入 `Runtime.WaitProcessReady`，与 `MaxMemoryBytes` 无关，Standalone 默认总是注入；Remote 不注入，`ProcessReady` 为 nil 时行为与原有一致）。此外，进入拨号循环后每次后续拨号尝试前（`attempts > 0`、退避 sleep 与首次 `window.Err()` 检查之后、`attempts++` 之前）也会调用一次 `ProcessReady` 复查，防止门控通过后进程二次崩溃时在 `RestartBackoff`（默认 1s）尚未到期的情况下把 3 次拨号在 0.6s 内打空而误置永久 `removed`：
  - **循环内复查的计时与 ctx**：复查传入外层 Pool 生命周期 ctx（`ctx := p.stopContext()`，非 `window`），因此不被 `window` 提前打断；`deadline` 在循环入口只计算一次、**不因复查续期**。复查前已超窗则直接 break 不多调钩子；复查返回 `nil` 后立即再检查一次 `window.Err()` 与 `deadline`，若等待已耗尽 `TotalWindow` 剩余时间则直接 break 走窗口耗尽收敛（`failReconnect` 且 `lastErr` 合并 `context.DeadlineExceeded`），不再发起超窗拨号。复查本身**不增加也不消耗 `MaxAttempts`**，每次实际执行的拨号（含首次）前恰好对应一次门控调用。
  - **存活判据与立即返回**：`WaitProcessReady` 的存活判据是 `w.proc` 非空、`p.ready.Load()` 为 true 且 `<-p.done` 未关闭（`ready` 在进程退出后不复位，必须同时检查 `done`）：已存活立即返回 `nil`，因此连接级回收、进程未死的瞬时故障以及「进程活着但 UNO 连不上」的循环内复查都不引入额外等待，拨号时点仍为 0/200/600ms；进程已退出或替换进程未发布且 `w.supervising == true` 时，在 `r.mu` 外通过 close-and-recreate 的 `w.changed` channel 阻塞等待，直到新进程发布（唤醒后重查条件）、`w.supervising` 变 false 或 ctx/Runtime 关闭信号到达（所有状态修改与 `close(ch)` 均在 `r.mu` 内完成，不漏唤醒）。复查只覆盖「进程又死了/未就绪」；若进程活着但持续无法通过 UNO 握手/探针，仍按原 `MaxAttempts`/`TotalWindow` 耗尽置 `removed`。
  - **错误与取消分支**：`w.supervising == false` 时 `WaitProcessReady` 返回包装 `errSupervisionStopped` 的错误；入口门控或循环内复查返回非 nil 且 Pool `ctx.Err() == nil` 时，Pool 都直接 `failReconnect` 把 Worker 置 `StateRemoved`（入口立即返回不拨号；循环内复查失败不再做剩余无效拨号）。Pool 只检查自身生命周期 ctx（`p.stopContext()`，对应 `healthStop`）的 `ctx.Err()`，不直接感知 Runtime 关闭：正常路径的安全性来自 `Converter.Close` 先关 `engine.Pool`（关闭 `healthStop` 使 `ctx.Err() != nil`）再关 Runtime 的顺序——此时 `WaitProcessReady` 因 Runtime 关闭（`errRuntimeClosed`）或 `ctx.Done()` 返回非 nil 时，Pool 看到 `ctx.Err() != nil` 便直接结束重连而不调用 `failReconnect`，也不打误导性的 worker removed 错误日志（循环内复查同样在 `ctx.Err() != nil` 时直接 `return`）。若绕过 `Converter.Close` 单独先关 Runtime 而 Pool 尚未关闭（`ctx.Err() == nil`），`WaitProcessReady` 返回 `errRuntimeClosed` 仍会触发 Pool 的 `failReconnect` 把该 Worker 置为 `removed`（不会卡在 `StateReconnecting`）。未知 endpoint 立即返回非 nil error 以暴露接线错误。`restart != nil` 的 RSS 路径先同步执行 `restart(ctx)` 成功后才起算 `TotalWindow`，且入口与循环内都不调用 `ProcessReady`；`Pool.Close` 只等健康循环不等重连 goroutine，故就绪等待不会卡住关闭。

## 6.2 进程探测

探测顺序：

```text
用户显式指定路径
        |
        v
环境变量配置
        |
        v
PATH 查找
        |
        v
操作系统默认安装位置
        |
        v
返回 LO_NOT_FOUND
```

平台：

| 系统 | 探测目标 |
| --- | --- |
| Linux | soffice |
| macOS | LibreOffice.app/Contents/MacOS/soffice |
| Windows | soffice.com / soffice.exe |

通过实际可执行文件探测版本。

不负责下载、安装或更新 LibreOffice。

## 6.3 实例目录

```text
runtime/
└── session-<id>/
    ├── worker-001/
    │   ├── profile/
    │   ├── tmp/
    │   └── logs/
    ├── worker-002/
    │   ├── profile/
    │   ├── tmp/
    │   └── logs/
    └── worker-003/
        ├── profile/
        ├── tmp/
        └── logs/
```

每个 Worker：

- 独立 LibreOffice 进程。
- 独立 UserInstallation。
- 独立 UNO 端口。
- 独立日志。
- 独立临时目录。
- 独立 Transport 连接。

## 6.4 启动参数

```bash
soffice \
  --headless \
  --nologo \
  --nodefault \
  --norestore \
  -env:UserInstallation=file:///tmp/go-libreoffice-convert/worker-001/profile \
  --accept="socket,host=127.0.0.1,port=20001;urp;StarOffice.ComponentContext"
```

必须使用 Loopback 地址。

不允许 Standalone 默认监听 `0.0.0.0`。

## 6.5 Standalone 连接流程

```text
ProcessManager.Start()
        |
        v
LibreOffice Process
        |
        v
UNO Listener Ready
        |
        v
TCPTransport.DialContext()
        |
        v
net.Conn
        |
        v
UNO Client
        |
        v
ComponentContext
        |
        v
Worker Ready
```

ProcessReady 不等于 ServiceReady。

Standalone 非 RSS 重连中的 `ProcessReady` 门控（`WaitProcessReady`）只等到「进程存活且端口 `waitReady` 通过」（进程本已就绪时立即返回）。首次门控把进程重启等待排除在 `TotalWindow` 之外；进入循环后的后续拨号前复查仍受固定 `deadline`（`TotalWindow` 墙钟）约束、不续期窗口。随后仍须通过实际 UNO 握手（`dialAndProbe`：握手、能力快照发现与干净度 `Probe`）和必要的 API 调用后，才能将 Worker 注册回 Worker Pool。

## 6.6 端口管理

每个实例独立使用 TCP 端口。

建议：

```text
Worker 1: 127.0.0.1:20001
Worker 2: 127.0.0.1:20002
Worker 3: 127.0.0.1:20003
```

不能仅通过端口探测判断服务可用。

端口冲突时重新分配，并以 UNO 握手验证最终服务。

端口分配采用「绑定 `127.0.0.1:0` 取端口后立即关闭」的方式：关闭与 LibreOffice 重新绑定之间存在 TOCTOU 窗口，同主机上具备 loopback 绑定权限的进程可抢占该端口并冒充 LibreOffice。由于 LibreOffice 自行创建 acceptor（无法接管已监听的 fd，`SO_REUSEPORT` 仅做负载分发而非所有权转移），且 TCP loopback 不提供可校验监听方 PID 的对端凭证，该风险在共享/多用户主机上作为已接受的残余风险保留。缓解体现在检测而非阻止：`waitReady` 的端口探测只能证明有进程监听；身份/协议校验依赖引擎后续的 UNO/URP 握手（协议属性协商 + `StarOffice.ComponentContext` 解析）——不实现 URP 的占位进程会在会话建立时失败，但能实现 URP 并提供组件上下文的本地攻击者仍可冒充。受信任单机环境不受影响。

## 6.7 优雅关闭

关闭顺序：

```text
Converter.Close()
        |
        v
拒绝新任务
        |
        v
等待运行任务
        |
        v
关闭 UNO Document
        |
        v
关闭 UNO Client
        |
        v
关闭 net.Conn
        |
        v
通过 UNO 请求 LibreOffice 退出
        |
        v
等待进程退出
        |
        +---- 正常退出
        |
        +---- 超时
                |
                v
           强制终止自有进程
                |
                v
           清理临时资源
```

只允许关闭 SDK 自己启动的 LibreOffice 进程。

---

# 7. Remote Runtime

## 7.1 设计目标

Remote Runtime 不启动 LibreOffice。

只负责：

- Endpoint 管理。
- SSH Transport 创建。
- Remote Worker 创建。
- UNO 连接。
- 健康检查。
- 故障摘除。
- SSH 连接重建。
- Worker Pool 调度。

## 7.2 Endpoint 配置

```go
type Endpoint struct {
    ID string

    Network string

    Address string
}
```

示例：

```go
endpoints := []Endpoint{
    {
        ID:      "worker-001",
        Network: "tcp",
        Address: "127.0.0.1:20001",
    },
    {
        ID:      "worker-002",
        Network: "tcp",
        Address: "127.0.0.1:20002",
    },
}
```

注意：

这里的 Address 是 SSH Server 所在机器能够访问的 UNO 目标地址，不是 Go 客户端直接访问的公网地址。

## 7.3 Remote 初始化

```text
Remote Runtime
       |
       v
读取 Endpoint
       |
       v
创建 Transport
       |
       v
SSH Transport
       |
       v
SSH TCP Connection
       |
       v
SSH Authentication
       |
       v
TCP Forwarding
       |
       v
net.Conn
       |
       v
UNO Client
       |
       v
Health Check
       |
       v
Worker Ready
```

v1.0 一个 Remote Runtime 使用一个 SSH 网关配置。

允许通过该网关连接多个 LibreOffice Endpoint。

如果需要连接不同 SSH 网关，可以创建不同 Remote Runtime 实例。后续再考虑 Endpoint 级别的独立 Transport 配置。

> **现状注记（2026-12-15）**：Endpoint 级独立 Transport 已实现：`Endpoint.Transport` 覆盖 Remote 默认 Transport；`pipe://NAME` 地址在未设置 Transport 时选择本机 LibreOffice 管道（`options.go`、`docs/sdk-guide.md` §1）。

## 7.4 Remote 连接恢复

SSH 连接异常：

1. 将 Worker 标记为 Unhealthy。
2. 停止向 Worker 分配任务。
3. 关闭 UNO Client。
4. 关闭 SSH Forwarded Channel。
5. 关闭 SSH Client。
6. 按退避策略重新创建 SSH 连接。
7. 重新认证。
8. 重新建立 UNO 连接。
9. 完成 Health Check。
10. 重新注册 Worker。

不能因为 SSH TCP 端口可以连接，就认为 UNO 服务已经恢复。

必须重新完成 UNO 握手。Remote 模式不注入 `ProcessReady` 进程就绪门控（SDK 不负责拉起远程进程），重连直接按 `ReconnectPolicy` 退避拨号并进入 `TotalWindow` 计时（`ProcessReady` 为 nil 时 Pool 行为与原有一致）。

---

# 8. 公共 API 设计

## 8.1 Converter

```go
type Converter struct {
    // unexported fields
}

func New(opts ...Option) (*Converter, error)

func (c *Converter) Convert(
    ctx context.Context,
    req *Request,
) (*Result, error)

func (c *Converter) HealthCheck(
    ctx context.Context,
) error

func (c *Converter) Version() VersionInfo

func (c *Converter) Capabilities(
    ctx context.Context,
) (*Capabilities, error)

func (c *Converter) Close() error
```

> **实现现状（2026-12-15）**：现行根包 `Converter` API 还包括 `NewWithContext(ctx context.Context, opts ...Option) (*Converter, error)`、`ConvertBatch(ctx context.Context, requests []*Request) ([]*Result, error)`、`ConvertStream(ctx context.Context, in <-chan *Request) <-chan *Result`、`ConvertIter(ctx context.Context, in iter.Seq[*Request]) iter.Seq2[*Result, error]`、`Runtime(ctx context.Context) (*RuntimeInfo, error)`、`RefreshCapabilities(ctx context.Context) error`、`Metrics() Metrics`、`WritePrometheus(w io.Writer) error`、`Preview(ctx context.Context, req *Request) (*Result, error)` 与 `ExtractText(ctx context.Context, req *Request) ([]TextSection, error)`。公共 API 形状以仓库根目录源码与 `docs/sdk-guide.md` §4 为准。

## 8.2 Mode

```go
type Mode uint8

const (
    ModeStandalone Mode = iota

    ModeRemote
)
```

## 8.3 Config

```go
type Config struct {
    Mode Mode

    Standalone StandaloneConfig

    Remote RemoteConfig

    Pool PoolConfig

    Timeout TimeoutConfig
}
```

> **实现现状（2026-12-15）**：现行 `Config` 在 `Mode`/`Standalone`/`Remote`/`Pool`/`Timeout` 之外还有 `Limits`、`Stream`、`Health`、`Reconnect`、`Retry`、`CapabilityRefreshInterval`；`StandaloneConfig` 另有 `Metadata`，`RemoteConfig` 另有 `TransferFiles`、`SharedPaths`（`Endpoint` 含 `Transport` 与 `Metadata`），`PoolConfig` 另有 `MaxMemoryBytes`。字段与选项以 `options.go` 及 `docs/sdk-guide.md` §2 为准。

## 8.4 StandaloneConfig

```go
type StandaloneConfig struct {
    Executable string

    WorkerCount int

    RuntimeDir string

    ProfileDir string

    StartupTimeout time.Duration

    ShutdownTimeout time.Duration

    // RestartLimit 为意外退出后的累计重启尝试上限（默认 3，<=0 归一化为 3，0 不表示禁用）；
    // 成功恢复后不清零。RSS 计划内回收不占也不检查累计额度，单次 RSS 事件只做 1 次重启尝试，
    // 并随 action 的 restartCtx 取消立即中止退避/waitReady。
    // 累计耗尽后记录 restart limit 错误日志并退出监督，该进程不再被拉起（RSS 单次失败或取消同样退出监督）。
    RestartLimit int

    // RestartBackoff 为每次重启尝试前的退避等待（默认 1s，<=0 归一化为 1s，可被 Close 打断）；
    // 单次启动失败或 waitReady 超时只消耗 1 次尝试额度并继续退避重试。
    RestartBackoff time.Duration
}
```

## 8.5 RemoteConfig

```go
type RemoteConfig struct {
    Endpoints []Endpoint

    SSH transport.SSHConfig

    Transport transport.Transport

    ConnectTimeout time.Duration
}
```

规则：

- 默认使用 SSH Transport。
- 如果指定自定义 Transport，则使用用户指定实现。
- SSH 和自定义 Transport 不允许同时设置，避免配置歧义。
- 不配置安全 Transport 时，不允许默认使用公网明文 TCP。
- TCPTransport 作为明确选择的实现，不作为 Remote 默认连接方案。

## 8.6 Request

```go
type Request struct {
    InputPath string

    OutputPath string

    InputFormat string

    OutputFormat string

    Options map[string]any
}
```

第一版只支持文件路径，不要求直接支持 Reader、Writer。

> **实现现状（2026-12-11，见 [决策 §6.28](decisions-and-open-questions.md#gate-a4-a5-2026-12-11)）**：上文为最初设计基线。实际公开 `Request` 已支持 `SourceReader`/`DestinationWriter` 字节流，并移除弱类型 `Options` map——将 6 个高频任务参数收敛为强类型字段（`Password`/`FilterName`/`Timeout`/`ReadOnly`/`Overwrite`/`InteractionHandler`，其中 `ReadOnly`/`Overwrite` 默认 `true`），同时通过 `LoadOptions`、`StoreOptions` 与 `FilterData`（加 `PDFExportOptions` 助手）保留对 LibreOffice 开放式 `MediaDescriptor` 与过滤器属性的跨版本扩展能力。
>
> **输出格式选填（2026-12-29，见 D23）**：`OutputFormat` 改为条件选填，优先级 `FilterName` > `OutputFormat` > `OutputPath` 文件扩展名。`FilterName` 为空且 `OutputPath` 带有效扩展名时可省略 `OutputFormat`（后缀规范化后回填引擎 `req.Format` 并体现在 `Result.OutputFormat`；`FilterName` 单独指定时 `Result.OutputFormat` 仍为空）；两者同时给出须归一化一致，否则报 `INVALID_CONFIG`；无扩展名（含 `.hidden`/`out.`）及 `DestinationWriter` 流模式须给 `OutputFormat` 或 `FilterName` 之一。

## 8.7 Result

```go
type Result struct {
    InputPath string

    OutputPath string

    InputFormat string

    OutputFormat string

    Size int64

    Duration time.Duration

    WorkerID string

    LibreOfficeVersion VersionInfo

    Status TaskStatus
}
```

`Status` 为任务终态（§11.3，D19 落地）：成功必为 `TaskSucceeded`；`TaskUnknown` 表示自导出即将派发（标志在调用前置位，偏保守）起远端效果无法确认，处置建议见 §11.3。

---

# 9. 转换引擎设计

## 9.1 转换链路

```text
Convert(ctx, request)
        |
        v
参数校验
        |
        v
输入格式识别
        |
        v
输出格式校验
        |
        v
获取 Worker
        |
        v
加载文档
        |
        v
查找 Export Filter
        |
        v
生成 Filter Properties
        |
        v
执行 Export
        |
        v
关闭 Document
        |
        v
校验输出文件
        |
        v
返回 Result
        |
        v
释放 Worker
```

## 9.2 UNO API

优先实现：

| UNO API | 用途 |
| --- | --- |
| XComponentContext | 获取上下文 |
| XMultiComponentFactory | 创建服务 |
| XComponentLoader | 加载文档 |
| XStorable | 保存和导出 |
| XCloseable | 关闭文档 |
| XComponent | 生命周期管理 |
| XPropertySet | 属性查询 |
| XNameAccess | Filter 查询 |

## 9.3 File URL

UNO 文档加载需要 URL。

必须通过 Go 标准库构建正确的 file URL，不允许简单字符串拼接。

需要测试：

- 空格路径。
- 中文路径。
- 特殊字符。
- Unix 绝对路径。
- Windows 盘符。
- Windows UNC 路径。
- 符号链接路径。

## 9.4 Filter

Filter 通过 LibreOffice 的 FilterFactory 运行时发现。

初始 Filter 候选：

| 输入格式 | 服务 | 输出 Filter |
| --- | --- | --- |
| DOCX | Writer | writer_pdf_Export |
| XLSX | Calc | calc_pdf_Export |
| PPTX | Impress | impress_pdf_Export |
| ODT | Writer | writer_pdf_Export |

不能假设所有 LibreOffice 版本都具有完全一致的 Filter 属性。

应以实际运行时查询结果为准（表中静态 Filter 名仅为 M2 初始示例；现行 `ResolveFilter` 不查静态映射表，按 `DocumentService` + 规范化 `Format`/`Extensions`/`Type` 匹配，多命中依次按 `DEFAULT` → `TypeDetection.Preferred` → `PREFERED` 消歧，见 D23）。

## 9.5 文档资源管理

一旦加载成功，必须保证文档关闭。

关闭文档时使用独立清理 Context，避免原始请求超时导致资源无法释放。

文档对象不能跨 Worker 使用。

---

# 10. Worker Pool 和并发设计

## 10.1 并发原则

```text
Worker Count = N
Worker Concurrency = 1
Pool Concurrency = N
```

一个 Worker 同一时间只处理一个转换任务。

## 10.2 Worker 接口

```go
type Worker interface {
    ID() string

    State() WorkerState

    Convert(
        ctx context.Context,
        req *engine.Request,
    ) (*engine.Result, error)

    HealthCheck(ctx context.Context) error

    Close(ctx context.Context) error
}
```

## 10.3 调度策略

v1.0 使用：

- 空闲 Worker 优先。
- FIFO 有界任务队列。
- 一个 Worker 一个任务。
- Worker 故障隔离。
- 有限恢复重试。

不实现复杂优先级调度和动态负载预测。

## 10.4 队列

```go
type PoolConfig struct {
    MaxWorkers int

    QueueSize int

    MaxTasksPerWorker int

    MaxWorkerLifetime time.Duration
}
```

队列必须有界。

队列满时返回明确错误，或者根据后续明确配置的等待策略处理。

不能无限排队、无限创建 Goroutine。

---

# 11. 生命周期状态机

## 11.1 Runtime

```mermaid
stateDiagram-v2
    [*] --> New
    New --> Starting
    Starting --> Ready
    Starting --> Failed
    Ready --> Degraded
    Degraded --> Ready
    Ready --> Stopping
    Degraded --> Stopping
    Failed --> Stopping
    Stopping --> Closed
```

## 11.2 Worker

```mermaid
stateDiagram-v2
    [*] --> Created
    Created --> Starting
    Starting --> Connecting
    Connecting --> Ready
    Connecting --> Failed
    Ready --> Busy
    Busy --> Ready
    Ready --> Unhealthy
    Busy --> Unhealthy
    Unhealthy --> Recovering
    Recovering --> Starting
    Recovering --> Failed
    Ready --> Draining
    Busy --> Draining
    Draining --> Stopped
```

## 11.3 Task

> **实现现状（2026-11-18，D19；2026-12-15 修订）**：终态枚举已落地为根包 `loconvert.TaskStatus`（`Result.Status`，见 `request.go`），引擎侧 `engine.Status` 与之 1:1 映射（根包 `taskStatusOf`）。原设计的 `TaskState`（含 Queued/Running）收敛为**只暴露终态**：同步 Convert/Batch/Stream 语义下 Queued/Running 不可观测，不实现，也没有回调/任务查询 API。2026-11-18 落地时 v1.0 无任务重试（FR-13 延后 v1.1）；2026-12-12 起任务重试纳入 v1.0 首发范围（§6.30 / SPEC-006 §12），默认关闭、上限 3（`Config.Retry.MaxAttempts` 0–3），仅文件路径任务在租到 Worker 后首次派发前确认连接断开且有空闲 Worker 时重试，所有尝试共享截止时间与执行槽位（`options.go`、`docs/sdk-guide.md` §3.2）。

```go
type TaskStatus uint8

const (
    TaskUnknown TaskStatus = iota // 零值：未分类结果保持保守

    TaskSucceeded

    TaskFailed

    TaskCanceled
)
```

`String()` 返回 `"unknown"`/`"succeeded"`/`"failed"`/`"canceled"`，非法值一律 `"unknown"`。成功（无错误）必为 `TaskSucceeded`。

**Unknown 判定口径**（引擎 `(*Error).taskStatus`，`internal/engine/task.go`）：

| 条件 | 终态 |
| --- | --- |
| 无错误 | Succeeded |
| `storeToURL` **即将派发**（标志在调用前置位；连接已断导致请求未发出即失败也计入，方向偏保守），op ∈ {export, close, finalize} 且引擎码 ∈ {TIMEOUT, CONNECTION, PROTOCOL, CLEANUP_FAILED} | **Unknown**（优先级高于 Canceled/Failed：即使 `ctx` 取消，远端导出也可能已生效） |
| 其余情形中错误链含 `context.Canceled` | Canceled |
| 其余失败（派发前失败、IO/输出校验等确定性失败） | Failed |

> **2026-12-13 实现补充**　Worker 全部下线时，`WORKER_UNHEALTHY` 的错误链可能包含后台重连的取消或超时。这种取消属于恢复流程，等待任务的终态为 `TaskFailed`。调用方主动取消任务仍按上表处理。

Unknown 表示远端效果无法确认——输出文件可能已生成或部分生成，调用方**不应盲目重试**，应先检查目标路径再决定后续动作。Remote 模式下尤其如此：转换请求已经发送，但 SSH 或 UNO 连接中途断开时，Go 端无法确认远程执行结果。其中 `finalize` 阶段的 Unknown 语义是**本地目标写入不确定**：此时远端导出已成功确认（输出文件已生成并通过校验），不确定来源是 `ctx` 取消及 `DestinationWriter` 返回的 EOF/网络等连接类错误，与 `export`/`close` 阶段的「远端效果不确定」相区分。引擎对不确定失败仍按 FR-08 排空/回收 Worker，交健康检查仲裁。

观测：`Metrics.TasksUnknown` 统计 Unknown 任务，是 `TasksFailed` 的**子集**（不确定结果仍计为失败，既有计数语义不变）；任务结果日志含 `task_status` 字段（值为上述 `String()`）。

---

# 12. 超时和取消

必须区分以下情况：

| 阶段 | 取消策略 |
| --- | --- |
| 任务排队 | 直接取消 |
| 等待 Worker | 直接取消 |
| TCP 连接建立 | 通过 Context 取消 |
| SSH 握手 | 取消时关闭底层连接 |
| SSH Forwarding 建立 | 支持建立阶段取消 |
| UNO 请求发送前 | 可以取消 |
| UNO 同步调用执行中 | 不保证可以中断 |
| Document Export 执行中 | 断开并隔离 Worker |
| 输出结果校验 | 根据 Context 取消 |

Go Context 不会自动停止 LibreOffice 正在执行的 UNO 同步方法。

对于已发送的 UNO 请求，超时后应根据连接状态和任务状态决定是否需要重建 Worker。

SSHTransport 的 Context 负责建立阶段，不代表 Context 取消后已经建立的 SSH/UNO 连接自动关闭。

已建立连接的生命周期由返回的 net.Conn 管理。

---

# 13. 错误体系

建议统一 Error Code：

```go
type ErrorCode string

const (
    ErrInvalidConfig ErrorCode = "INVALID_CONFIG"

    ErrLibreOfficeNotFound ErrorCode = "LO_NOT_FOUND"

    ErrProcessStart ErrorCode = "PROCESS_START_FAILED"

    ErrProcessExit ErrorCode = "PROCESS_EXITED"

    ErrTransportDial ErrorCode = "TRANSPORT_DIAL_FAILED"

    ErrSSHAuthentication ErrorCode = "SSH_AUTH_FAILED"

    ErrSSHHostKey ErrorCode = "SSH_HOST_KEY_INVALID"

    ErrSSHForward ErrorCode = "SSH_FORWARD_FAILED"

    ErrUNOConnect ErrorCode = "UNO_CONNECT_FAILED"

    ErrUNOProtocol ErrorCode = "UNO_PROTOCOL_ERROR"

    ErrQueueFull ErrorCode = "QUEUE_FULL"

    ErrTimeout ErrorCode = "CONVERSION_TIMEOUT"

    ErrCanceled ErrorCode = "CONVERSION_CANCELED"

    ErrUnsupportedFormat ErrorCode = "UNSUPPORTED_FORMAT"

    ErrDocumentLoad ErrorCode = "DOCUMENT_LOAD_FAILED"

    ErrWrongPassword ErrorCode = "WRONG_PASSWORD"

    ErrDocumentExport ErrorCode = "DOCUMENT_EXPORT_FAILED"

    ErrOutputInvalid ErrorCode = "OUTPUT_INVALID"

    ErrWorkerUnhealthy ErrorCode = "WORKER_UNHEALTHY"

    ErrExecutionUnknown ErrorCode = "EXECUTION_UNKNOWN"

    ErrInternal ErrorCode = "INTERNAL_ERROR"

    ErrClosed ErrorCode = "SDK_CLOSED"
)
```

> **实现现状（2026-12-11）**：公共码共 **22 个**，既有 21 个码的字符串值一律不变；新增 `INTERNAL_ERROR` 接管「非引擎错误 / 未识别引擎码」的兜底，新增 `WRONG_PASSWORD` 区分交互通道确认的密码错误。`EXECUTION_UNKNOWN` 语义**收窄**为引擎无法分类的执行结果，即引擎 `CodeIO` 落在 load/export/finalize 之外的 op（如 stage/acquire）；`CodeIO` 在 OpLoad → `DOCUMENT_LOAD_FAILED`、OpExport/OpFinalize → `DOCUMENT_EXPORT_FAILED` 的映射保留。「远端效果不确定」由 `Result.Status == TaskUnknown`（§11.3）表达，不由 `EXECUTION_UNKNOWN` 表达。

统一错误结构：

```go
type Error struct {
    Code ErrorCode

    Op string

    WorkerID string

    Message string

    Cause error
}
```

要求：

- 保留原始错误。
- 支持 errors.Is 和 errors.As。
- 不记录私钥、口令和敏感认证信息。
- 不将文档内容写入日志。
- 区分 Transport、UNO 和转换层错误。
- 重试必须依据任务执行状态。

---

# 14. 安全要求

## 14.1 文件安全

- 限制输入文件大小。
- 限制允许访问的文件目录。
- 防止输出路径穿越。
- 每个 Session 独立临时目录。
- 只读加载原始文档。
- 默认禁用宏执行。
- 避免自动更新外部链接。
- 检查输出文件真实性。

## 14.2 进程安全

- 使用低权限账户运行 LibreOffice。
- Standalone 只管理自身创建的进程。
- Remote 只管理自身连接。
- 限制临时目录访问权限。
- 禁止 UNO 端口对公网开放。
- 对异常文档实施 Worker 隔离。

## 14.3 SSH 安全

- SSH 私钥不进入日志。
- 不允许关闭 Host Key 校验。
- 不使用 InsecureIgnoreHostKey。
- 使用专用 SSH 账号。
- 禁止密码认证。
- 限制端口转发目标。
- 定期轮换密钥。
- SSH 认证失败不降级到普通 TCP。
- SSH 连接关闭时关闭其 UNO Forwarded Channel。

---

# 15. 兼容性设计

## 15.1 LibreOffice 版本

实现 VersionInfo：

```go
type VersionInfo struct {
    Major int

    Minor int

    Patch int

    BuildID string

    Raw string
}
```

## 15.2 能力检测

不能仅凭版本号判断功能是否存在。

应当：

1. 获取版本。
2. 获取 UNO 服务信息。
3. 查询 FilterFactory。
4. 查询实际 Filter。
5. 验证必要属性。
6. 建立 Capabilities。

## 15.3 兼容矩阵

至少覆盖：

- 最低支持版本。
- 当前稳定版本。
- 最新测试版本。

DOCX、XLSX、PPTX、ODT 都需要真实转换测试。

版本支持结论必须来自 CI 集成测试，而不是版本号推断。

---

# 16. 项目目录结构

```text
go-libreoffice-convert/
├── go.mod
├── go.sum
├── README.md
├── LICENSE
├── CHANGELOG.md
├── AGENTS.md
│
├── convert.go
├── options.go
├── errors.go
├── version.go
│
├── transport/
│   ├── transport.go
│   ├── tcp.go
│   ├── ssh.go
│   ├── ssh_config.go
│   └── errors.go
│
├── internal/
│   ├── engine/
│   │   ├── converter.go
│   │   ├── pipeline.go
│   │   ├── request.go
│   │   ├── result.go
│   │   └── validate.go
│   │
│   ├── worker/
│   │   ├── worker.go
│   │   ├── pool.go
│   │   ├── scheduler.go
│   │   ├── state.go
│   │   ├── queue.go
│   │   ├── health.go
│   │   └── recovery.go
│   │
│   ├── runtime/
│   │   ├── runtime.go
│   │   ├── factory.go
│   │   ├── standalone/
│   │   │   ├── runtime.go
│   │   │   ├── process.go
│   │   │   ├── discover.go
│   │   │   ├── profile.go
│   │   │   ├── endpoint.go
│   │   │   └── lifecycle.go
│   │   │
│   │   └── remote/
│   │       ├── runtime.go
│   │       ├── endpoint.go
│   │       ├── worker.go
│   │       ├── connection.go
│   │       └── reconnect.go
│   │
│   ├── uno/
│   │   ├── client.go
│   │   ├── resolver.go
│   │   ├── context.go
│   │   ├── service.go
│   │   ├── document.go
│   │   ├── desktop.go
│   │   ├── property.go
│   │   └── exception.go
│   │
│   ├── urp/
│   │   ├── bridge.go
│   │   ├── connection.go
│   │   ├── encoder.go
│   │   ├── decoder.go
│   │   ├── message.go
│   │   ├── request.go
│   │   ├── response.go
│   │   ├── object.go
│   │   └── release.go
│   │
│   ├── unotype/
│   │   ├── typeclass.go
│   │   ├── type.go
│   │   └── registry.go
│   │
│   ├── filter/
│   │   ├── factory.go
│   │   ├── registry.go
│   │   ├── detect.go
│   │   ├── property.go
│   │   └── pdf.go
│   │
│   └── platform/
│       ├── executable.go
│       ├── process_unix.go
│       ├── process_windows.go
│       ├── signal_unix.go
│       └── signal_windows.go
│
├── examples/
│   ├── standalone/
│   ├── remote/
│   └── batch/
│
├── docs/
│   ├── architecture.md
│   ├── uno-urp.md
│   ├── transport.md
│   ├── ssh-security.md
│   ├── conversion.md
│   ├── compatibility.md
│   └── development.md
│
├── testdata/
│   ├── docx/
│   ├── xlsx/
│   ├── pptx/
│   └── odt/
│
└── tests/
    ├── integration/
    ├── compatibility/
    └── stress/
```

说明：

- `transport` 是公开扩展 Package，允许使用者实现自定义 Transport。
- `internal/uno` 不依赖 `transport`。
- `internal/urp` 不依赖 Runtime。
- SSH 相关实现全部位于 `transport`。
- 不允许 SSH 依赖向 UNO、URP 和转换引擎传播。
- `unotype/` 子树按已落地文件列出（D20，2026-11-23）；其余子树保留设计示意，文件名与实现存在出入。

---

# 17. AI 编程任务拆分

## 17.1 Gate 0：纯 Go UNO/URP 技术验证

必须首先完成：

| ID | 任务 | 优先级 |
| --- | --- | --- |
| G0-01 | UNO IDL 和 URP 规范研究 | P0 |
| G0-02 | URP 握手 | P0 |
| G0-03 | 消息编解码 | P0 |
| G0-04 | UNO Type System | P0 |
| G0-05 | Remote Object Reference | P0 |
| G0-06 | ComponentContext 获取 | P0 |
| G0-07 | Desktop 服务创建 | P0 |
| G0-08 | DOCX 加载 | P0 |
| G0-09 | PDF 导出 | P0 |
| G0-10 | 文档关闭与对象释放 | P0 |

Gate 0 验收通过后，才能进入 Runtime 全面开发。

## 17.2 Gate 1：基础 SDK

| ID | 任务 | 优先级 |
| --- | --- | --- |
| T001 | 工程初始化 | P0 |
| T002 | Transport 接口和 TCPTransport | P0 |
| T003 | UNO Client | P0 |
| T004 | Conversion Engine | P0 |
| T005 | Converter 公共 API | P0 |
| T006 | Worker 接口和状态机 | P0 |
| T007 | FilterFactory | P0 |
| T008 | 错误和日志体系 | P0 |

## 17.3 Gate 2：Standalone

| ID | 任务 | 优先级 |
| --- | --- | --- |
| T009 | LibreOffice 自动探测 | P0 |
| T010 | 版本探测 | P0 |
| T011 | Profile Manager | P0 |
| T012 | Endpoint Manager | P0 |
| T013 | Process Manager | P0 |
| T014 | Standalone Worker | P0 |
| T015 | 单实例转换 | P0 |
| T016 | 多实例 Worker Pool | P1 |
| T017 | 异常恢复 | P1 |

## 17.4 Gate 3：Remote + SSH

| ID | 任务 | 优先级 |
| --- | --- | --- |
| T018 | SSHTransport | P0 |
| T019 | 私钥解析 | P0 |
| T020 | known_hosts 校验 | P0 |
| T021 | SSH Forwarding | P0 |
| T022 | net.Conn 资源包装 | P0 |
| T023 | Remote Runtime | P0 |
| T024 | 多 Endpoint 调度 | P0 |
| T025 | SSH 断线恢复 | P1 |
| T026 | 执行状态不确定处理 | P0 |

## 17.5 Gate 4：稳定性

| ID | 任务 | 优先级 |
| --- | --- | --- |
| T027 | 有界任务队列 | P0 |
| T028 | Worker Health Check | P0 |
| T029 | Worker Recycling | P1 |
| T030 | 并发压力测试 | P0 |
| T031 | 内存泄漏测试 | P0 |
| T032 | 跨平台测试 | P0 |
| T033 | LibreOffice 版本兼容测试 | P0 |

## 17.6 Agent 开发要求

每个任务必须有：

- 任务目标。
- 前置依赖。
- 修改文件范围。
- 接口定义。
- 实现代码。
- 单元测试。
- 集成测试。
- 验收命令。
- 验收结果。
- 已知问题。
- 剩余任务。

禁止 AI Agent：

- 使用命令行转换替代 UNO。
- 使用 Python/Java 替代纯 Go 实现。
- 使用 CGO 绕过协议开发。
- 为了测试成功而忽略 SSH Host Key。
- 让 UNO Bridge 依赖 SSH 实现。
- 省略错误检查。
- 使用无限队列或无限 Goroutine。

---

# 18. 测试和验收标准

## 18.1 Transport 契约测试

所有 Transport 实现都应满足：

1. DialContext 成功时返回可双向读写的 net.Conn。
2. 连接失败时返回明确错误。
3. 建立阶段支持 Context 超时和取消。
4. 返回的连接支持 Close。
5. Close 能释放该 Transport 创建的连接资源。
6. 重复 Close 不发生崩溃。
7. 连接建立后支持 Deadline。
8. 不修改传输中的 UNO 数据。
9. 不依赖 UNO 协议。
10. 不在日志中输出敏感凭据。

## 18.2 SSH 验收

| 验收项 | 标准 |
| --- | --- |
| SSH 连接 | 能成功建立 |
| 公钥认证 | 成功 |
| Host Key | 校验成功 |
| 错误 Host Key | 拒绝连接 |
| 错误私钥 | 拒绝连接 |
| 未授权账号 | 拒绝连接 |
| Forwarding | 能到达指定 UNO 端口 |
| 未授权端口 | Forwarding 被拒绝 |
| SSH 断开 | UNO 连接感知失败 |
| Close | 同时释放 SSH Channel 和 Client |
| 并发 | 多 Worker 独立 SSH 会话 |
| 认证失败 | 不允许明文降级 |

## 18.3 UNO Bridge 架构验收

必须验证：

- UNO Bridge 构造参数只有 net.Conn。
- UNO Bridge 不导入 SSH Package。
- UNO Bridge 不导入 Transport 实现 Package。
- 使用 Mock net.Conn 可以执行协议单元测试。
- TCP 和 SSH Transport 都能完成同一套 UNO 集成测试。
- 更换 Transport 不需要修改 UNO Bridge。

## 18.4 Standalone 验收

- 自动探测已有 LibreOffice。
- 能启动单个实例。
- 能配置多个实例。
- 每个实例 Profile 独立。
- 每个实例端口独立。
- 能完成 UNO Ready 验证。
- 能转换 DOCX/XLSX/PPTX。
- 能优雅关闭。
- 能检测进程意外退出。
- 能恢复失败 Worker。

## 18.5 Remote 验收

- 远程 SSH 连接成功。
- 公网环境通过 SSH 隧道完成转换。
- 公网无法直接连接 UNO 端口。
- 能连接多个远程 Worker。
- SSH 连接断开能触发 Worker 摘除。
- SSH 服务器恢复后能重新连接。
- Remote Close 不会终止远程 LibreOffice。
- 远端文件路径可访问。
- 执行结果不确定时不盲目重试。

## 18.6 工程验收

```bash
CGO_ENABLED=0 go build ./...

go test -race ./...

golangci-lint run
```

跨平台构建：

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...

GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...

GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build ./...

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
```

最终还需要在各平台实际安装的 LibreOffice 环境中进行集成测试。

---

# 19. 性能和资源回收

> **实现现状（2026-12-15，修订 2026-11-16 D16）**：三阈值均已实现。`MaxTasksPerWorker`/`MaxWorkerLifetime` 经根包 `PoolConfig.MaxTasksPerWorker`/`MaxWorkerLifetime` → 引擎 `WithRecycling`（0 关闭；回收重建 UNO 连接而非 LO 进程）生效；`PoolConfig.MaxMemoryBytes` 为 Standalone 自管 LibreOffice 进程树的 RSS 阈值（0 关闭），经 `RecycleAboveRSS` → 引擎 `WithMemoryRecycle` 接入（`options.go:145-147`、`convert.go:570-579`），超限时排空并重启自有进程，就绪后重连并经健康探针恢复，已在本机与 Windows 真机验证（`docs/compatibility.md` §7/§8）。Remote 模式非零值在 `New` 以 `INVALID_CONFIG` 拒绝（RSS 回收仅适用于 Standalone）。2026-11-16 D16 原注记「`MaxMemoryBytes`/RSS 监控延期、未实现，根 Config 与引擎 Options 均不暴露内存阈值」已由 2026-12-12 首发范围（§6.30 / SPEC-006 §12）修订，见 `docs/decisions-and-open-questions.md` D16 修订注记。**RSS 单事件重试与取消口径（2027-01-02 E+）**：单次 RSS 恢复只做 1 次重启尝试（不占也不检查 `RestartLimit` 累计额度），其 `restartCtx` 取消会同步打断重试退避与 `waitReady`，墙钟上界为一次停启周期（见 §6.38 决策 B2）而非多轮预算叠加；RSS 恢复仍受 `TotalWindow` 外「计划内重启时间单独计算」规则约束（`TotalWindow` 在 `restart(ctx)` 成功后才起算）。

建议支持：

```go
type RecyclingConfig struct {
    MaxTasksPerWorker int

    MaxWorkerLifetime time.Duration

    MaxMemoryBytes uint64
}
```

规则：

- 一个 Worker 同一时间一个任务。
- 转换任务数量达到阈值后回收。
- 达到运行时间阈值后回收。
- 连接级回收（`MaxTasksPerWorker`/`MaxWorkerLifetime`）触发非 RSS 重连时若进程仍存活，`ProcessReady`（`WaitProcessReady`）立即返回，不引入额外等待（进程已退出时才先等监督拉起新进程）。
- RSS 超过限制后停止分配新任务。
- 当前任务结束后关闭并重建实例。
- 失效 Worker 不进入调度池。
- Remote Worker 回收只关闭远程连接，不关闭远程进程。

内存监控针对 LibreOffice 独立进程 RSS，而不是 Go Runtime 的内存统计。

这些回收策略初期采用可选配置，不预先设定未经压测验证的性能参数。

---

# 20. 技术风险

| 风险 | 等级 | 应对策略 |
| --- | --- | --- |
| 纯 Go URP 实现复杂 | 高 | Gate 0 先行验证 |
| UNO 对象生命周期 | 高 | 实现引用管理和明确所有权 |
| 同步 UNO 调用取消 | 高 | 连接隔离、Worker 恢复 |
| 不同 LO 版本差异 | 高 | Filter 运行时发现和实测 |
| SSH 生命周期管理 | 中 | 每 Worker 独立 SSH 会话 |
| SSH Host Key 管理 | 中 | known_hosts 校验 |
| Remote 文件路径 | 中 | 明确远端路径语义 |
| 长时间运行资源增长 | 中 | Worker Recycling |
| 多实例 Profile 冲突 | 中 | 独立 Profile 和 Session |

---

# 21. 官方资料与源码参考

## 21.1 LibreOffice 官方资料

- LibreOffice SDK API Reference：  
  https://api.libreoffice.org/docs/idl/ref/

- LibreOffice SDK Development Tools：  
  https://api.libreoffice.org/docs/tools.html

- LibreOffice Developer Guide：  
  https://wiki.documentfoundation.org/Documentation/DevGuide

- XComponentLoader：  
  https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1frame_1_1XComponentLoader.html

- XStorable：  
  https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1frame_1_1XStorable.html

- XCloseable：  
  https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1util_1_1XCloseable.html

## 21.2 Go SSH 资料

- golang.org/x/crypto/ssh：  
  https://pkg.go.dev/golang.org/x/crypto/ssh

- SSH knownhosts：  
  https://pkg.go.dev/golang.org/x/crypto/ssh/knownhosts

- OpenSSH sshd_config：  
  https://man.openbsd.org/sshd_config

开发时需要选择支持 `Client.DialContext` 的 x/crypto 版本，并验证其 Go 版本兼容性。

## 21.3 建议本地拉取的源码

- LibreOffice Core：  
  https://github.com/LibreOffice/core

- LibreOffice SDK：  
  https://github.com/LibreOffice/sdk

- LibreOffice SDK Examples：  
  https://gerrit.libreoffice.org/sdk-examples

- Stirling-PDF：  
  https://github.com/Stirling-Tools/Stirling-PDF

- unoconv：  
  https://github.com/unoconv/unoconv

以上参考源码固定到具体 Git Commit，避免 AI Agent 不同开发任务引用不一致的上游版本。

---

# 22. v1.0 最终技术基线

| 领域 | 决策 |
| --- | --- |
| 项目 | go-libreoffice-convert |
| 语言 | Go |
| CGO | 禁止 |
| UNO 实现 | Pure Go |
| 转换接口 | UNO API |
| 默认 Runtime | Standalone |
| Standalone 进程 | SDK 自动管理 |
| LibreOffice 安装 | 用户自行安装 |
| Standalone 实例 | 默认 1，支持多实例 |
| Remote Runtime | SDK 连接远程服务 |
| Remote 安全 | SSH 隧道 |
| SSH 认证 | 公钥认证 |
| Host Key | known_hosts |
| 传输抽象 | Transport Interface |
| Transport 输出 | net.Conn |
| UNO Bridge | 只依赖 net.Conn |
| 默认本地传输 | TCP |
| 默认远程传输 | SSH |
| 其他传输 | 可通过自定义 Transport 扩展 |
| 单 Worker 并发 | 1 |
| Worker Pool | 支持 |
| 文档转换 | XComponentLoader + XStorable |
| Filter | FilterFactory 运行时发现 |
| 故障恢复 | Worker 级别 |
| 文件传输 | 内置：`Request.DirectStream` 经 UNO 流回调传输；Remote 可经 SSH 通道搬运文件（`Remote.TransferFiles`）或用 `Remote.SharedPaths` 映射共享目录 |

## 最终架构原则

go-libreoffice-convert 必须遵循以下原则：

1. **转换业务与底层通信分离。**
2. **Runtime 与 Transport 分离。**
3. **Transport 与 UNO Bridge 分离。**
4. **UNO Bridge 只依赖 `net.Conn`。**
5. **SSH 认证和隧道管理完全位于 Transport 层。**
6. **Standalone 和 Remote 共享同一套 UNO Bridge 与转换引擎。**
7. **每个 Worker 具有独立的连接和资源生命周期。**
8. **所有外部资源都必须有明确的所有权和释放机制。**
9. **纯 Go 和无 CGO 是不可妥协的技术约束。**
10. **先完成 UNO/URP PoC，再展开完整 SDK 开发。**

这份文档作为 go-libreoffice-convert v1.0 的统一技术设计基线。后续实现以此文档为准；如确实需要调整架构，应先更新技术决策和相关接口，再进行代码修改。
