# MaaSilverPalace 1.1.0 — MaaFramework / MaaEnd Ecosystem Alignment & Real-Time Kernel Design Spec

**Baseline:** `fc8ba0f894ee7e743d64f589794560f0206160b8` (`dev`, preserving merged `SECURITY.md`, User Agreement `#8`, and `1.0.1` empirical bugfix findings)
**Target Version:** `1.1.0`
**Primary Upstream References:**

1. `MaaEnd/MaaEnd` (`v2` branch: `AGENTS.md`, `coding-standards.md`, `scene-manager.md`, `assets/interface.json`, `assets/tasks/setting/Keymap.json`, `assets/tasks/ProtocolSpace.json`, `assets/tasks/pretasks/LaunchGamePC.json`, `agent/go-service/autofight/autofight.go`, `agent/go-service/pkg/maafocus/maafocus.go`, `agent/cpp-algo/source/MapNavigator/semantic/{find_action.cpp, trigger_action.cpp}`, `agent/cpp-algo/source/MapLocator/MatchStrategy.cpp`)
2. `MaaXYZ/MaaFramework` (`v6.0.0`, `3.1-PipelineProtocol.md`, `3.3-ProjectInterfaceV2.md`, `2.4-ControlMethods.md`) & `MaaXYZ/MaaPracticeBoilerplate` & `@nekosu/maa-tools` (`1.4.3`)
3. `OneDragon-Anything/ZenlessZoneZero-OneDragon` (`config/auto_battle/全配队通用.sample.yml`, `conditional_operation/{operator.py, operation_executor.py, state_recorder.py}`)
4. `SilverCueKit` (`cue.hpp`, `bank.f32` `74,240` bytes, 24/24 raw AV sequences, 62/62 labeled traces)

## 1. Core Architectural Philosophy ("Pipeline 管流程，Go/C++ 管难点")

1. **Human-Owned ProjectInterface V2 (`assets/interface.json` + `assets/tasks/**/*.json`)**:
   - `assets/interface.json` and pure-ASCII `assets/tasks/**/*.json` are the **sole declarative source of truth**.
   - `tools/ifgen`, `internal/catalog/{builtin.go, compiler.go}`, `tools/configgen`, `config/registry.toml`, `scripts/resgate.py`, `scripts/gen_architecture_map.py`, and `scripts/gen_topology_docs.py` are **permanently deleted**.
   - Validation uses official `tools/validate_schema.py` (`tools/schema/{interface,interface_import,pipeline,custom.action,custom.recognition}.schema.json`) and `@nekosu/maa-tools` + `@nekosu/prettier-plugin-maafw-sort`.
   - `install/` is the standard assembled workspace (`deps/` for SDKs, `.cache/` for downloads, `dist/` for release archives); `maatools.config.mts` actively points `vscode.agents` and `test.agent` to `install/agent/maasp`.
2. **PI v2 Native Ergonomics (`cases[].option`, `hotkey`, `global_option` + `setting`, Honest `controller`)**:
   - Keybindings use PI v2 native `"type": "hotkey"` in `assets/tasks/setting/Keymap.json` (`global_option` + `setting` with `default_expand: false`), overriding both regular Pipeline nodes and `__AutoFightAction*` / `__NavAction*` sub-nodes via `{Keymap*.primary}` integer VK placeholders (plus `local.toml` `[input.keymap]` fallback for direct CLI tests).
   - Task options use `cases[].option` cascading hierarchy (max 3–5 top-level options per task; category cascades into category-specific stages; reward switch cascades into refill switch; low-frequency knobs fold behind an `Advanced` switch).
   - Global combat defaults live in `assets/tasks/setting/Combat.json` (`global_option` + `setting`), while combat tasks expose a collapsed `Combat_TaskOverride` (`type: "switch"`, `default_case: "No"`) matching `MaaEnd`'s `AutoFightSetting`.
   - Monthly Pass popup is handled automatically inside `SceneAnyEnterWorld` (`[JumpBack]__ScenePrivateMonthlyPassClaim`, `max_hit: 1, pre_delay: 1200`) — never exposed as a standalone task or toggle.
   - `Win32-Background` uses `SendMessageWithWindowPos` (zero cursor flicker) and is listed **only** on verified pure-2D tasks; 3D mouselook tasks (`CombatStamina`, `RunBounties`, `RunHilbert`, `PrologueAssist`, and 3D venue navigation) require foreground controllers (`Win32-Front`, `Linux-Gamescope`, `Linux-ScreenCast`, `MacOS-Front`).
3. **SceneManager & Honest Pipeline Outcomes**:
   - Public scene entry/check nodes live in `pipeline/Interface/{Scene.json, InScene.json, AutoFight.json}`; internal transitions live in `pipeline/SceneManager/__ScenePrivate*.json`.
   - Recognition nodes **never** pre-deduct stamina, free-time, bounty quota, or room counters; counters update strictly after post-settlement/post-transition verification.
   - `on_error` never swallows task failures into main-loop exits that falsely report task success; fatal fallback paths execute `FalseAction` to preserve failure status.
   - Safety boundary is **no payment and no gacha** (`哲人石`, `哲石炼取`, `礼包中心`, `破幕1次/10次`, `¥/￥`). The blanket top-right `280×65` coordinate ban and `allowRedline` hack are removed so story skip (`跳过`), home, and settings back buttons work naturally.
4. **Shared L0 Runtime (Fixed-Account `LocalState`, Borrowed-Frame Safety, Single `InputBus`, `maafocus`)**:
   - Single-account `LocalStateStore` (`<PI_USER_DATA_DIR>/state/local_state.json`, file-locked atomic update) persists camera/motion calibration, verified game settings (updated immediately on exit restore), confirmed 4-slot party roster, and discovered unlocked tiers (used strictly as initial search hints, never permanent caps). Multi-account UID switching, daily auto-skip ledgers, and stamina time-extrapolation are deleted.
   - `Session` obeys `maa-framework-go/v4` single-borrow rules (`GetController()` / `GetResource()` called at most once per callback); cross-frame comparisons must call `CloneROI` / `CloneRGBA` so `CacheImageInto` buffer reuse never aliases prior frames.
   - Single `InputBus` verifies foreground game HWND/PID, tracks action-owned `heldKeys`/`heldMouse`, cancels cleanly via `context.Context`, and releases **only** owned held keys on blur/stop (zero virtual gamepad stubs, zero blind `W/A/S/D/Shift/Alt` key-up broadcasts).
   - User-facing notifications use `EmitFocus` (`_GO_SERVICE_FOCUS_` temporary node via `ctx.RunAction`).
5. **C++20 `sp_native` & Real-Time Combat / 3D `FIND + TRIGGER` Navigation**:
   - `SilverCue` C++ math, `bank.f32`, thresholds, and lock-ordered monotonic fusion semantics remain **100% identical** to `SilverCueKit` (`24/24` raw AV, `62/62` traces); `ProcessAudioStreamState` moves handshake/stop atomics onto engine-owned heap state with deterministic thread join on stop/destruction and immediate per-hop fusion submission.
   - `LocateMinimapLCN` caches precomputed basemap LCN features by basemap hash and uses coarse-to-fine search + subpixel peak refinement (`< 5 ms` per query); `build_sp_native.py` prioritizes MSVC 2022 x64 on Windows.
   - Single unified preemptive combat executor (`CombatExecutor`) consumes declarative character/team JSON schemes (`data/combat/schemes/*.json`, shipping `ashley_cordelia_cynthia_tinsley.json` + role fallback), guarantees one consumer per warning event, throttles fallback exit recognition to `5s` while HUD is active, and checks `pause_exit_nodes` immediately when HUD hides (cleanly separating Weekly Boss survival, phase transition, `历练完成/成功` kill banner, and reward beacon appearance).
   - 3D navigation deletes fake pixel-as-meter `CorridorController`/`VirtualNoGoDisc` theater and implements `MaaEnd`-style `FIND + TRIGGER + Local MapLocator` across Normal Dungeons (hourglass -> combat -> reward book/double-ring), Weekly Bosses (`永恒与瞬息` & `告别与焚毁` post-victory double-ring homing without minimap), and Hilbert Hotel (room objective-to-doorway spatial binding, non-fabricated latch/lamp heading hints, `1.0s` + frame-bounded tracker, `CloneROI` card highlight + active confirm button check, and true room-completion quota).
