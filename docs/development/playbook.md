# MaaSilverPalace 工程实战手册与配方

本手册汇总 **FFI / 句柄安全**、**Windows OS 陷阱**、**核心算子性能画像** 与 **新增 L3 业务域端到端配方**。

---

## 1. FFI 与句柄生命周期安全

1. **单次借用 `GetController()` / `GetResource()` 防 UAF（`AG-03`）**：
   - 在 `maa-framework-go/v4` 的 `AgentServer` 回调中，重复调用 `tasker.GetController()` 或 `tasker.GetResource()` 会跨 IPC 销毁前序封装指针，引发随机 Use-After-Free 崩溃。
   - 统一在每个回调入口调用 `platform.NewSession(...)`，由 `Session` 单次获取并向下传递。借用视图严禁缓存到全局变量或后台 goroutine。
2. **`ipcMu` 严格串行化与禁止裸 `go func()`（`AG-04`）**：
   - MaaFramework `Transceiver::send_and_recv_impl` 非并发安全。经 `Session` 发出的 `Stopping()`、`Capture()`、`RunRecognitionDirect()` 与输入动作均由 `ipcMu` 串行保护，且回调内严禁对 `PostStop()` 调用 `.Wait()`（会造成单线程队列自死锁）。
3. **跨帧图像拷贝（`CloneRGBA` / `CloneROI`）**：
   - `Session.Capture()` 使用 `CacheImageInto` 原地复用 `1280×720×4`（`3.69 MB`）帧缓冲以消除 25 Hz 下 ~90 MB/s 的 GC 抖动。凡需跨下一次抓帧留存对比的图像（如卡牌高亮对比、位移差分），必须显式调用 `CloneRGBA` 或 `CloneROI`。
4. **C++20 `sp_native` FFI 生命周期**：
   - Go 侧 `platform.SilverCueHandle` 以 `sync.RWMutex` 保护原生句柄，确保 `Close()` 与 `PushPCM`/`PushRGBA`/`PopEvents` 不会发生竞态释放。
   - 原生侧 `sp_native` 通过 `capture_mu_` 保护采集状态，WASAPI Process Loopback COM 激活采用引用计数管理，且音频线程在停止或析构时确定性 join。

---

## 2. Windows OS 常见陷阱与防坑

1. **`GetForegroundWindow` 零回调检测**：
   - 前台状态与窗口枚举优先直接调用 `GetForegroundWindow` 等无回调 API，规避 Go `syscall.NewCallback` 全局 `2000` 槽位上限耗尽导致的运行期 panic。
2. **`SendMessageWithWindowPos` vs `Seize`**：
   - 实证表明《白银之城》`UnrealWindow` 下纯 2D 点击可使用后台 `SendMessageWithWindowPos`（不抢焦点）；涉及 3D 视角伺服与扫描码闪避/移动的 6 个任务必须使用前台控制器（`Seize` / `InputBus` 前台租约）。
   - 失焦、停止或异常退出时，`InputBus.ReleaseOwned()` 仅释放本动作自己按下的键位，禁止盲发全键抬起广播。
3. **Auto-HDR 位掩码精准识别**：
   - 预检优先查询 Win11 24H2+ `GET_ADVANCED_COLOR_INFO_2`；解析注册表 `AutoHDREnable` 时按位掩码判定（`val & 0x1 == 0` 为显式关闭，`(val & 0x1 != 0) && (val & 0x1000 != 0)` 为显式开启），避免 SDR + ACM 误报。
4. **`64×36` `WindowFromPoint` 遮挡预检**：
   - 采用 `64×36` 采样网格执行 `WindowFromPoint` 命中测试（自动跳过 `WS_EX_TRANSPARENT` 鼠标穿透桌宠/桌面歌词），只对真实非穿透遮挡告警。
5. **`parentwatch` 孤儿自毁**：
   - Agent 启动后挂载 `parentwatch`（Windows 使用 `OpenProcess(SYNCHRONIZE)` + `WaitForSingleObject(0)` 而非纯 PID 轮询），宿主崩溃或更新退出后 1 秒内自毁，避免锁死动态库文件。
6. **`LocalStateStore` 陈旧锁恢复**：
   - `<PI_USER_DATA_DIR>/state/local_state.json` 使用原子写入 + 文件锁保护；加锁时依据锁文件内记录的 PID 存活性与 TTL 判断是否为崩溃残留的陈旧锁并安全接管。

---

## 3. 性能画像（`1280×720` 基准）

| 组件 / 算子                          | 后端 / 机制                    | 典型延迟 / 指标         | 说明与工程约束                                                           |
| :----------------------------------- | :----------------------------- | :---------------------- | :----------------------------------------------------------------------- |
| `Session.Capture` (`CacheImageInto`) | `purego` 原地缓冲复用          | `< 0.4 ms`              | 避免高频循环下 ~90 MB/s 堆分配                                           |
| `ppocr_v6/small`（单局部小 ROI）     | MaaFW ONNX (CPU)               | `p50 ~70 ms`            | 小 ROI 串行识别优于 GPU 派发开销                                         |
| `ppocr_v6/small`（全帧 / 多行合批）  | MaaFW ONNX (DirectML)          | `p50 ~400 ms`           | 适用于商店词条、大面板多行文本合批后按坐标反拆                           |
| `LocateMinimapLCN`                   | C++20 `sp_native` LCN 金字塔   | `~5.9 ms`               | 4 槽 LRU 底图 LCN 缓存 + 粗到精搜索与亚像素峰值细化                      |
| `SilverCue` 音画融合预警             | C++20 `sp_native` + WASAPI     | `5 ms` 帧跳（240 样本） | 与 `SilverCueKit` 数学对齐，实测音画融合 `AV=62/62`                      |
| `ExitGuard` 战斗退出检查             | Go `internal/c3/exit_guard.go` | `5 s` HUD 活跃期节流    | 活跃战斗期每 `5 s` 触发一次退战 OCR；HUD 隐藏时立即检 `pause_exit_nodes` |

优化铁律：**高频循环零 OCR**（战斗/咖啡/小地图均由 Go/C++ 像素或音频算子驱动）；Ariadne 先扫已知局部小锚点，未命中且非黑屏才回退全屏扫描。

---

## 4. 配方：端到端新增一个 L3 业务域 / 任务

1. **定义任务与选项（`assets/tasks/<Name>.json`）**：
   - 使用纯 ASCII 文件名与键名，顶层选项不超过 `5` 个（低频选项通过 `cases[].option` 级联）。
   - 仅纯 2D 任务挂载 `Win32-Background`，3D 视角/移动任务仅声明前台控制器。
2. **注册到 `assets/interface.json` `import[]`**：
   - 在 `assets/interface.json` 的 `import` 数组中引入 `tasks/<Name>.json`，无需任何代码生成器。
3. **补齐双语 i18n 文案**：
   - 在 `assets/locales/interface/zh_cn.json` 与 `assets/locales/interface/en_us.json` 同步添加 `$` 前缀显示键。
4. **编写声明式管线（`assets/resource/base/pipeline/domains/<domain>/`）**：
   - 复用 `Interface_Scene_*`、`Interface_InScene_Interrupts`、`Scene_AnyEnterWorld` 与 `Action_ReturnFalse`。
   - 节点说明写 `"desc"`（禁止 `"doc"`），英文 OCR 使用 `(?i)...\\s*`。
5. **（可选）添加 Go Custom 组件（`internal/domain/<domain>/`）**：
   - 遵守 `AG-01..AG-04, AG-06..AG-08`（零兄弟域导入、单文件 `<= 500` 行、`internal/` 禁放 `*_test.go`）；添加编译期接口断言与 `platform.NewSession(...)`。
   - **双处同步注册**：`internal/host/runtime.go` + `tools/schema/custom.{action,recognition}.schema.json`。
6. **无窗口 `CustomController` 回归测试与校验**：
   - 单元测试放入 `tests/unit/<pkg>/`，跨模块与 C++ 管线回放放入 `tests/integration/`（禁止把 `*_test.go` 混进 `internal/` 或 `cmd/`）。
   - 执行 `pnpm format && pnpm check && uv run python scripts/verify_repo.py --dev`。

---

## 5. 实战踩坑与反回归纪律

1. **禁止凭记忆猜协议字段、坐标与英文文案**：
   - 凡涉及 MaaFW / PI V2 / Binding / MSE 字段名与语义，必须先查 `maallmwiki` 与本地 `.cache/{maallmwiki,maafw-docs,mse-docs}/`。
   - 英文客户端文案必须来自 `1280×720` 实机截图，严禁拍脑袋翻译（实证纠偏：`Time Itinerary` 而非 `Schedule Planner`、`Knightly Joust` 而非 `Knight's Duel`、`Select Catalysts` / `Privilege Card` / `Memento` 而非 `Boon` / `Courtesy Card` / `Souvenir`、`Shut Up Shop` / `Service Failed` / `Gauntlet Complete`）。
2. **禁止在既有巨石文件或入口脚本上无限叠补丁（`AG-08`）**：
   - `cmd/*`、`scripts/*`、`internal/cli/root.go` 是组合根与入口，严禁塞入具体业务逻辑（`cmd/**/*.go <= 200` 行，生产 Go 文件硬上限 `<= 500` 行）。
   - 同一模块出现多职责时必须按职责分文件或建子目录，禁止平铺堆叠 800~1600 行单文件。
   - 修 Bug 先删除错误逻辑与历史兼容别名，禁止通过叠加 `post_delay`、`max_hit`、重试壳或旁路补丁让代码越写越长却不增功能。
3. **管线与 Go 代码双端零容忍死代码 / 0 引用僵尸**：
   - 迁移旧架构时必须同步清除旧节点与旧覆盖层，绝不保留 0 引用的「兼容别名」（曾因 `navigation/world.json` 残留 7 个 0 引用旧节点在 MSE 中暴露坏味道）。
   - 依赖机械门禁守底：`pipelines/dag` 从 `interface.json` + `tasks/` + 生产 Go 代码（排除 `*_test.go`）做全图 BFS 反向可达检查 + 模板图 0 引用闭环；Go 侧以 `deadcode -test ./...` 拦截不可达导出符号。
4. **语义红线严禁使用高频歧义裸词**：
   - 实机复核证明三个高危误杀源：裸词 `Store` 会误拦希尔伯特旅馆局内商店标题 `Store` 与回血桌 `Restore HP`；裸词 `Summon` 会误拦大世界 `Summon Mount` 与同谋 `Summon`；活动页首项页签 `Starlight Gleaning` 放入红线会导致刚进 `City Events` 即被 ESC 退场。
   - 红线只能匹配强语义付费/抽卡短语（如 `哲石炼取`、`Philosopher's Stone`、`Please play in moderation and spend responsibly`、`Open Treasure Eggs`、`¥/￥/$`），并用回归单测永久锁死白名单。
5. **测试统一归口 `tests/`，严禁污染源码目录（`AG-07`）**：
   - `internal/` 与 `cmd/` 仅存放生产源码；所有单元测试归入 `tests/unit/`，集成与实机回放归入 `tests/integration/`。
   - 测试文件一律按业务语义命名，严禁出现 `fixwave_test.go`、`track_b_test.go`、`trackc_*_test.go` 这类按历史开发批次起名的杂乱文件。
