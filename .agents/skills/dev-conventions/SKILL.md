---
name: dev-conventions
description: 通用 Go 项目开发准则与代码审查清单（偏重 Go 语言落地）。在编写、重构、重命名、删除或审查 Go 代码，组织文件与测试，设计公共 API，或同步变更文档时使用：涵盖按所有权组织文件、领域命名、context 优先、删除薄包装、现代 Go 惯用法、基准 b.Loop、synctest 并发测试、测试自包含与按领域合并、变更的文档同步，以及可直接执行的 Code Review 流程与评审意见模板。
---

# Go 开发准则与代码审查

> **定位**：本 Skill 是一套**通用、可落地的 Go 工程准则**，同时服务于两件事：
>
> 1. **写代码**：作为实现与自检的依据（第 1–6 节 + 第 8 节清单）。
> 2. **做评审**：作为 Code Review 的核对表与意见输出规范（第 0 节流程 + 第 8 节清单）。
>
> **规则来源**：提炼自一次真实的 Go 代码审查整改（薄包装删除、测试合并、领域重命名、签名与文档同步等），已剥离项目特定上下文，适用于一般 Go 项目。规则描述的是**通用工程习惯**，示例中的包名仅用于说明。
>
> **与项目规范的关系**：若项目已有 `AGENTS.md` / `CONTRIBUTING.md` / 架构文档 / lint 配置，它们优先级更高；本 Skill 用于补齐通用 Go 习惯，冲突时以项目规范为准并上报，不自行取舍。

## 0. 使用场景与工作流

### 0.1 开发时

1. 新建、移动、重命名或删除文件/类型前，先按第 1、2 节确认归属与命名。
2. 实现过程中按第 3–5 节约束写法、错误、测试与配置。
3. 提交前按第 8 节清单自检，并运行项目规定的验证命令（至少 `go vet ./...`、`go test ./...`、`go test -race ./...`、覆盖率与 lint）。

### 0.2 评审时

1. **理解意图**：先弄清变更要解决什么问题，再逐项核对清单，不凭个人偏好否决。
2. **按清单核对**：用第 8 节逐条检查；每条意见引用规则编号（如"违反 3.1 删除薄包装"）。
3. **给出可落地建议**：意见必须包含**具体文件/位置 + 怎么改**，不只说"这里不好"。参照 0.3 模板。
4. **验证结论**：对有疑问的行为变更，要求或自行运行相关测试/竞态/覆盖率命令，用结果说话。

### 0.3 评审意见模板

```
[严重程度] 规则 X.Y — 一句话问题
位置：path/to/file.go:42
现状：<当前写法或行为>
建议：<具体修改方式或示例代码>
理由：<违反的准则 / 可能的风险>
```

严重程度建议：`blocker`（必须改，合并前阻断）、`major`（应改）、`minor`（可改）、`nit`（风格/可选）。

---

## 1. 文件与代码组织

### 1.1 按所有权共置，消除"声明孤岛"

一个文件承载一个内聚主题。类型、常量、方法、校验逻辑放在**拥有该概念**的文件里；当一个独立文件只剩一两个声明、且其内容能被现有文件自然吸收时，删除它而不是保留。

```
改动前：widget/status.go（只有 Status 枚举与 String）
        widget/convert.go（Widget.Validate 散落其中）
改动后：删除 status.go，Status 与 Widget、Convert 一起放在 widget.go
```

判断标准：删除这个文件后，读者能否在"描述同一件事"的文件里找到它的全部内容。

### 1.2 就近放置与函数顺序

- 私有 helper 紧邻调用处，或集中放在文件末尾的 helper 区；不要插在导出 API 中间。
- 函数顺序：导出 API 在前 → 未导出实现 → helper；命令行入口函数（`main`）放最后。
- 确实需要违反顺序约定时，写带理由的 `//nolint:funcorder // <原因>`，不要裸写 nolint。

### 1.3 文件名跟随主类型

文件中的主类型改名时，文件名与构造器一并改：

```
Handler  → Interaction
handler.go → interaction.go
NewHandler → NewInteraction
```

---

## 2. 命名与公共 API

### 2.1 用接收者方法替代带 nil 检查的自由函数

```go
// 改动前：调用方每次都要把对象传来传去
func pathOf(r *Request) string {
    if r == nil {
        return ""
    }
    return r.Path
}

// 改动后：nil 安全由接收者保留，调用点更短
func (r *Request) pathOf() string {
    if r == nil {
        return ""
    }
    return r.Path
}
```

### 2.2 `context.Context` 作为第一个参数

```go
func do(args Args, cfg Config, ctx context.Context) error // 禁止
func do(ctx context.Context, args Args, cfg Config) error // 推荐
```

所有子函数、回调型接口保持一致顺序。

### 2.3 公共 API 不泄漏内部类型

- 用类型别名导出"纯值"配置/枚举类型：`type Limits = internal.Limits`（仅在确实需要复用时）。
- 导出函数签名、结构体字段中不出现 `internal/...` 包的具体类型；内部哨兵、常量可由使用方直接用标准库机制消费。
- 错误用 `%w` 包装，调用方用 `errors.Is` / `errors.As` 分类；不要导出自定义错误"判断函数"来替代标准库（见 3.1）。

### 2.4 重命名必须全量同步

一次重命名要同时更新：类型声明、构造器、所有调用方、接口实现、字段/变量名、注释文案、测试函数名、基准测试名、示例与文档。遗漏任何一处都会造成"新旧名字并存"的维护负担。在评审中，发现重命名残留应视为缺陷。

---

## 3. 简洁性与现代 Go

### 3.1 删除薄包装

若一个函数体只有一行标准库表达式，且唯一作用是"把某个包/依赖挡在调用方之外"，应删除它，让调用方在需要处直接使用标准库机制。

```go
// 改动前：只为隐藏对 os 的依赖
func isMissing(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// 改动后：调用方直接表达意图
if errors.Is(err, fs.ErrNotExist) {
    // ...
}
```

**保留的例外**：包装承载了领域语义（如 `IsRetryable(err)` 定义了业务重试集合）、是稳定对外契约、或在多处重复出现且统一含义。删除包装若改变了架构约束，应在同一次变更中更新相关文档。

### 3.2 使用标准库现代惯用法

- 泛型指针/小工具函数用 `new(v)` 等标准形式，配合 `//go:fix inline` 提示工具迁移。
- 错误分类用 `errors.Is` / `errors.As`，错误链用 `%w`；日志用 `log/slog`。
- 优先 `slices` / `maps` / `min` / `max` / `for range n` 等标准库能力，不手写等价样板。
- 基准循环 Go 1.24+ 用 `for b.Loop()`，不写 `for range b.N`（见 4.3）。
- 接口遵循"消费方定义、返回具体类型"（accept interfaces, return structs），避免大而全的接口。

### 3.3 变量声明

- 逻辑相关的局部变量用 `var (...)` 分组并初始化。
- 变量声明紧靠首次使用点，不要在函数顶部堆积所有变量。

```go
var (
    result = make([]Item, 0, len(in))
    errs   []error
)
```

### 3.4 保留"为什么"注释

删除代码时保留描述**意图、不变量、外部约束**的注释；只删除单纯复述代码的注释。行为变化时必须同步更新相关注释，避免注释与实现不一致。

---

## 4. 测试

### 4.1 按被测领域合并测试文件

测试文件按**被测对象/领域**组织，不按场景拆分：同一主题的行为用不同测试函数覆盖。

```
改动前：queue_test.go / status_test.go / sync_test.go
改动后：合并为 engine_test.go，用 TestQueueFull / TestStatusString / TestSyncHelpers 区分场景
```

### 4.2 单元测试自包含、可重复

- 不依赖外部服务、网络、真实进程或固定路径；用内存 fake / stub / 接口注入替代。
- 临时目录用 `t.TempDir()`，清理用 `t.Cleanup()`；并行测试注意共享状态。
- 并发时序优先用 `testing/synctest` 的 fake clock + `Wait` 精确控制（见 4.4），不能用裸 `time.Sleep` 碰运气；确实需要真实时钟时用 channel / barrier / gate 同步。
- 需要可选探针的测试，使用不可达端点或显式失败分支，不要在单测里拉起真实组件。

### 4.3 标准库 `testing` + 表驱动

- 用标准库 `testing`，不引入第三方断言库；用 `t.Helper()` 封装断言辅助函数。
- 多场景用表驱动 + 子测试：

```go
cases := []struct {
    name string
    in   string
    want string
}{
    {"empty", "", ""},
    {"basic", "abc", "abc"},
}

for _, tc := range cases {
    t.Run(tc.name, func(t *testing.T) {
        if got := transform(tc.in); got != tc.want {
            t.Errorf("transform(%q) = %q, want %q", tc.in, got, tc.want)
        }
    })
}
```

- 基准测试 Go 1.24+ 用 `for b.Loop() { ... }`，不写 `for range b.N { ... }`：`b.Loop` 让每轮前后自动完成计时暂停/恢复与重置，仍可用 `b.ReportAllocs()`，无需再手写 `b.ResetTimer()`。

```go
func BenchmarkParse(b *testing.B) {
    for b.Loop() {
        parse(benchInput) // b.Loop 自动管理计时与迭代次数
    }
}
```

### 4.4 并发测试：`testing/synctest`

> 依据：<https://pkg.go.dev/testing/synctest>（Go 1.25+ 稳定；`synctest.Sleep` 为 Go 1.27+）。浓缩要点如下，不展开文档全文。

- **Bubble 隔离**：`synctest.Test(t, fn)` 在独立 bubble 中运行 fn，其中启动的 goroutine 同属 bubble。测试必须自包含：不跨 bubble 交互、不用网络（用 fake）、不起外部进程、不留后台 goroutine。
- **Fake 时钟**：bubble 内 `time` 用虚拟时钟（起点 2000-01-01 UTC），仅当所有 goroutine 都 durably blocked 时才推进；测试瞬间完成，杜绝 `Sleep` 拖慢与竞态。
- **同步原语**：`synctest.Wait()` 等到 bubble 内除自己外所有 goroutine 都 durably blocked（channel 收发、`sync.Cond.Wait`、`WaitGroup.Wait`、`time.Sleep` 属于 durable block；mutex、I/O、系统调用不算）。`synctest.Sleep(d)` 是 Go 1.27+ API；本项目需保持 Go 1.26 兼容时，用 `time.Sleep(d)` + `synctest.Wait()`（下方示例即如此），不要使用 `synctest.Sleep`。
- **约束**：`synctest.Wait()` 只能在 bubble 内调用，且同一 bubble 内不得由多个 goroutine 并发调用（否则会 panic）；bubble 内创建的 channel/Timer/Ticker 不能在 bubble 外操作；`WaitGroup` 首次 `Add`/`Go` 后绑定 bubble（包级值变量 `var wg sync.WaitGroup` 有已知限制，用 `new(sync.WaitGroup)` 规避）；`T.Cleanup` 在 bubble 内执行，`T.Run/Parallel/Deadline` 禁用；`synctest.Test` 不可嵌套调用。
- **适用场景**：超时/取消、定时重试、`context.AfterFunc`/`WithTimeout`、竞态窗口等"等一会儿再看状态"的测试。用 `synctest.Wait()` 替代 sleep 后再断言，结果确定且零等待。

```go
func TestDeadline(t *testing.T) {
    synctest.Test(t, func(t *testing.T) {
        ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
        defer cancel()
        time.Sleep(5 * time.Second)
        synctest.Wait()
        if ctx.Err() != context.DeadlineExceeded {
            t.Fatalf("ctx.Err() = %v", ctx.Err())
        }
    })
}
```

### 4.5 名称同步与覆盖率基线

- 被测类型重命名时，测试名同步更新（见 2.4）。
- 删除测试前先测量覆盖率，删除后重新测量，不低于项目基线（如 85%）并在变更说明中登记数字。禁止悄悄降低覆盖率。

---

## 5. 变更与配置约定

### 5.1 默认安全 + 条件覆盖

新增模式/开关时，先构造安全的默认值，再按显式条件覆盖；不要让特殊路径成为默认。

```go
func newConfig(opts Options) Config {
    cfg := Config{Mode: ModeLocal, Timeout: opts.Timeout} // 默认本地、安全
    if opts.Remote {                                      // 显式开启才走特殊路径
        cfg.Mode = ModeRemote
        cfg.Endpoint = opts.Endpoint
    }
    return cfg
}
```

仅在该模式下有意义的 flag / 环境变量，必须在 usage、帮助文本和注释中标注生效条件，避免被静默忽略。

### 5.2 签名变更同步全部调用方

修改 helper / 公共函数签名时，同时更新：所有调用点、测试、文档示例、usage 文本。测试应拆分为覆盖默认路径与显式路径的子测试。

### 5.3 非关键探测失败不阻断主流程

对"尽力而为"的探测（如版本号附带的环境信息、健康检查预览），失败时降级返回而非让整个命令失败；在注释中写明该行为是有意的。

---

## 6. 文档同步

### 6.1 同批次同步

行为、API 或架构发生变化时，在同一次变更中更新全部受影响内容：代码注释、usage/help、README、示例、架构说明、决策/变更记录。不允许"代码先合、文档后补"。

### 6.2 约束变更如实登记

约束被放宽或收窄时，**保留原文作为基线**，追加实现状态说明，而不是改写历史让约束看起来从未存在。

### 6.3 决策记录结构

重大变更的决策记录建议包含：决策、理由、实现要点、对约束/测试/覆盖率的影响、验证结果（命令与关键数字）。

---

## 7. 反模式速查

| 反模式 | 正确做法 |
|--------|----------|
| 新增只隐藏 import 的一行包装函数 | 在使用点直接用标准库机制（3.1） |
| 为两三个声明新建独立源文件 | 并入拥有该概念的文件（1.1） |
| `foo(args, cfg, ctx)` | `foo(ctx, args, cfg)`（2.2） |
| 导出签名里塞入 `internal/...` 类型 | 用纯值别名，公共 API 不泄漏内部类型（2.3） |
| 按场景拆一堆 `xxx_test.go` | 按领域合并（4.1） |
| 单测里启动真实服务或用 `Sleep` 等时序 | 内存 fake；并发用 `synctest`（4.2、4.4） |
| 基准写 `for range b.N`（Go 1.24+） | 用 `for b.Loop()`（4.3） |
| 重命名只改声明 | 同步调用点、测试名、基准名、文档（2.4） |
| 改完代码不改 usage / 决策记录 | 同批次全量同步（6.1） |
| 裸写 `//nolint:funcorder` | `//nolint:funcorder // <理由>`（1.2） |
| 评审意见只说"这里不好" | 引用规则编号 + 具体位置 + 修改建议（0.3） |

---

## 8. 审查清单

> 开发时逐项自检；评审时逐项核对，未通过项按 0.3 模板给出意见。

- [ ] 文件按所有权共置，无"声明孤岛"，文件名与主类型一致（1.1、1.3）
- [ ] helper 就近放置，入口函数最后，nolint 带理由（1.2）
- [ ] 方法优于带 nil 检查的自由函数；`ctx` 为第一参数（2.1、2.2）
- [ ] 公共 API 不泄漏内部/第三方类型；错误链可 `errors.Is/As`（2.3）
- [ ] 重命名已全量同步（类型、调用点、测试名、基准名、文档）（2.4）
- [ ] 无单表达式薄包装；如有删除，已同步相关架构/文档（3.1）
- [ ] 使用标准库现代惯用法；`var` 分组、声明靠近使用（3.2、3.3）
- [ ] 保留了意图/不变量/外部约束注释（3.4）
- [ ] 测试按领域合并、自包含、表驱动、无真实外部依赖（4.1–4.3）
- [ ] 基准用 `for b.Loop()`；并发测试用 `synctest` 或 channel/barrier 同步，无裸 `Sleep` 竞态（4.3、4.4）
- [ ] 删除测试前后核对覆盖率，不低于基线（4.5）
- [ ] 模式开关默认安全、条件覆盖；usage 标注生效条件（5.1）
- [ ] 签名变更已同步调用方与测试；非关键探测失败不阻断（5.2、5.3）
- [ ] 行为/架构变更已同步注释、usage、README、示例与决策记录（6.1–6.3）
- [ ] 验证通过：`go vet` / `go test` / `go test -race` / 覆盖率 / lint / 构建
