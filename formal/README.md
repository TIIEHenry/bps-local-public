# 并发逻辑的 TLA+ 检查

这两个小模型用于检查槽位交接和启动限速。TLC 枚举配置范围内可达的状态。修改 Go 调度逻辑时，需要同步核对模型里的操作顺序，并用 Go 测试重现关键交错。

## 运行

在项目根目录使用 Python 3 和 Java 21 运行以下命令。

```sh
python3 scripts/check-tla.py
```

脚本从 [TLA+ v1.8.0](https://github.com/tlaplus/tlaplus/releases/tag/v1.8.0) 下载 `tla2tools.jar`，校验固定的 SHA-256 后逐个运行模型。检查过程只使用临时目录，无需 BPS 账号。离线时可以指定同一版本的本地文件，脚本仍会核验摘要。

```sh
TLA2TOOLS_JAR=/path/to/tla2tools.jar python3 scripts/check-tla.py
```

CI 在独立的 Ubuntu 任务中运行这两项检查。模型违反性质时，日志中的 `State` 序列给出可复现的执行顺序。先对照 Go 代码判断问题出在实现还是模型，再把能发生的反例写成确定性的回归测试。

## 槽位交接

[Admission.tla](Admission.tla) 对应 [admission.go](../internal/gateway/admission.go) 的 `dispatch` 和 `acquireSlot`。[默认配置](Admission.cfg) 使用一个账号、一个槽位和三个请求。第一个请求持有槽位，另外两个已排队。

释放和分配在同一把锁内完成。收到槽位通知的请求先处于 `reserved`，通过最后一次检查才进入 `active`。服务停服信号和单个请求的取消信号可以先后到达。

- `OneOwner` 要求预留或持有槽位的请求合计至多一个。
- `NoLateReservation` 和 `NoLateConfirmation` 分别检查停服后不能新分配槽位，也不能把已预留的槽位确认为可用。
- `NoCancelledConfirmation` 检查已取消的请求不会转为活动状态。
- `EventuallyDrained` 检查停服后这批请求最终全部退出。这里假设已就绪的清理工作能够继续执行。

例如 A 释放槽位后，B 收到通知，随即服务停服，B 的请求上下文还未取消。B 在确认时必须退回槽位。[Go 回归测试](../internal/gateway/admission_slots_test.go) 分别覆盖停服发生在分配前和分配后的两种顺序。模型不判断已获准请求何时写入网络。

## 启动限速

[StartRate.tla](StartRate.tla) 对应 [start_rate.go](../internal/proxy/start_rate.go) 的 `runDispatch`。WebSocket 拨号和 `response.create` 分别计数，模型一次检查其中一套限速逻辑。它假定限速已开启，同一账号使用同一授权身份，配置保持不变。

[默认配置](StartRate.cfg) 有三个请求，等待队列最多容纳两个。滚动窗口长两个离散时间单位，每个窗口最多启动两次。时钟只在窗口内还有启动记录时前进。这个时间单位用于枚举窗口边界，实际服务的窗口为一秒。

- `QueueConsistent`、`PermitConsistent` 和 `FIFO` 检查队列容量、许可归属与启动顺序。
- `RollingBudget` 根据实际记录的启动时间检查每个滚动窗口的次数。
- `CancellationFence` 和 `ClosureFence` 检查已取消的等待请求不会启动，限速器关闭后也不会新增启动记录。
- `AllRequestsSettle` 要求这批请求最终完成或退出。这里假设可执行的步骤会继续推进，包括归还许可和清理等待请求。

例如一个请求刚拿到发送许可就被取消。它必须归还许可、离开队列，并保留原有启动额度。[Go 回归测试](../internal/proxy/start_rate_test.go) 还会检查发送函数没有被调用。模型省略了真实网络、握手重试、等待超时和授权版本变化。

## 复跑关键交错

以下命令在启用 Go 竞态检测的环境中重复运行三条测试，无需加载 TLA+ 工具。

```sh
go test -race ./internal/gateway ./internal/proxy \
  -run '^Test(AdmissionServiceCancellation(PreventsGrantOnRelease|AfterGrantPreventsConfirmation)|StartRateRechecksCancellationAfterAcquiringDispatch)$' \
  -count=30
```
