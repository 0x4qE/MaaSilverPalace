# MaaSilverPalace 1.1.0 MaaEnd Ecosystem Alignment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:dispatching-parallel-agents to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Rebuild `MaaSilverPalace 1.1.0` cleanly on top of baseline `fc8ba0f` so that ProjectInterface V2, Pipeline `SceneManager`, VS Code MSE / `@nekosu/maa-tools` workflows, C++20 `sp_native` (`SilverCue` + cached `LocateMinimapLCN`), unified preemptive combat, and 3D `FIND + TRIGGER` navigation strictly conform to `MaaEnd` (`v2`), MaaFramework v6, and `ZZZ-OneDragon` architecture.

**Architecture:** Declarative hand-authored PI v2 (`assets/interface.json` + ASCII `assets/tasks/**/*.json`) and Pipeline v2 (`Interface/Scene*.json`, `InScene.json`, `AutoFight.json` + `SceneManager/__ScenePrivate*.json`) own all 2D flows, cascading options, `hotkey` bindings, and popup recovery. A lean Go Agent (`cmd/maasp`, `CGO_ENABLED=0`) + C++20 `sp_native` shared library owns only real-time audio-visual parry/dodge fusion, single-executor preemptive combat, 3D target homing/doorway traversal, Scarlet Gambit EV solving, Coffeehouse QTE/order matching, and fixed-account `LocalState` persistence.

**Tech Stack:** MaaFramework v6.0.0, ProjectInterface V2 (`v2.12`), Go 1.24+ (`maa-framework-go/v4`, `CGO_ENABLED=0`), C++20 (`CMake` / MSVC 2022 x64 / GCC / Clang), Python 3.12+ (`uv`, `jsonschema`), Node (`@nekosu/maa-tools`, `@nekosu/prettier-plugin-maafw-sort`).

**Spec:** `docs/superpowers/specs/2026-12-28-maaend-ecosystem-alignment-spec.md`

## Global Constraints

- Base resolution is `16:9` (`1280x720`); `16:10` custom stretching is out of scope.
- Never generate or overwrite `assets/interface.json` or `assets/tasks/**/*.json` from Go; delete `tools/ifgen`, `internal/catalog/{builtin.go, compiler.go}`, `tools/configgen`, `config/registry.toml`, `scripts/resgate.py`, `scripts/gen_architecture_map.py`, and `scripts/gen_topology_docs.py`.
- All `assets/tasks/**/*.json` filenames MUST be pure ASCII; all user-visible labels use `$` i18n keys in `assets/locales/interface/{zh_cn,en_us}.json`.
- Safety boundary is strictly **no payment and no gacha** (`SP_Scene_RedlineGuard` + semantic payment/gacha text checks); remove blanket top-right `280x65` pixel ban and `allowRedline`.
- Borrowed MaaFramework handles (`*maa.Context`, `*maa.Tasker`, `*maa.Controller`, `*maa.Resource`) are valid only within the current callback; call `GetController()` / `GetResource()` at most once per callback; copy pixels via `CloneROI`/`CloneRGBA` before any cross-frame comparison.
- Keep `SilverCue` math, `data/silver_cue/bank.f32`, thresholds, `40ms` cross-color veto, `210ms` refractory, and lock-ordered monotonic commit time byte-identical (`AV = 62/62, miss = 0`).
- Zero internal `v1/v2/v3` suffixes on `MaaSilverPalace` types, packages, or files; version is `1.1.0`.

## Whole-System Interface Contract

- `internal/catalog`:
  - `LoadProject(interfacePath string) (*Project, error)` (reads `assets/interface.json` + `import` fragments with JSONC comment stripping)
  - `(*Project).ResolveTask(taskName string, controllerName string, resourceName string, choices map[string]any) (entry string, override map[string]any, err error)`
- `internal/platform`:
  - `CloneRGBA(src *image.RGBA) *image.RGBA`, `CloneROI(src image.Image, roi image.Rectangle) *image.RGBA`
  - `EmitFocus(ctx *maa.Context, content string)`, `EmitFocusThrottle(ctx *maa.Context, interval time.Duration, content string)`, `EmitFocusModal(ctx *maa.Context, content string)`
  - `type LocalStateStore struct` -> `NewLocalStateStore(userDataDir string) *LocalStateStore`, `Load() (LocalState, error)`, `Update(func(*LocalState)) error`
  - `type InputBus struct` -> `PressKey(ctx context.Context, act SemanticAction, hold time.Duration) error`, `HoldKey(act SemanticAction) error`, `ReleaseKey(act SemanticAction) error`, `ReleaseOwned()`, `VerifyForeground() bool`
  - `LocateMinimapLCN(...) (MinimapPose, bool)` (backed by C++ basemap-cached coarse-to-fine ZNCC `< 5 ms`)
- `internal/c3`:
  - `type CombatExecutor struct` -> single preemptive action executor consuming `CombatScheme` (`data/combat/schemes/*.json`), `SilverCueSensor`, and `PauseExitNodes`
  - `type FindRequest struct` (`TargetNode string`, `TargetTexts []string`, `StopNode string`, `TriggerNode string`, `MaxDuration time.Duration`, `AllowMount bool`) -> `RunFindAndTrigger(sess *platform.Session, bus *platform.InputBus, servo *CameraServo, req FindRequest) (FindOutcome, error)`

## Review Focus

1. **Dangling stack reference on C++ audio thread stop/failure**: `RealtimeEngine::StartProcessAudio` must own handshake/stop atomics on heap/member state and join worker thread cleanly on stop/destruction (`TestSilverCueRepeatedStartStopLifecycle`).
2. **`CacheImageInto` frame-pointer aliasing across frames**: Comparing before/after frames in WorldMap pan or Hilbert card click must compare `CloneROI` snapshots, never two slices of the mutated `Session` backing buffer (`TestCloneROIPreventsBufferReuseAliasing`).
3. **Unfocused window blind key-up pollution**: Losing foreground focus or stopping a task must release ONLY keys/buttons recorded in `InputBus` owned-hold state, never broadcasting unheld `W/A/S/D/Shift/Alt` key-ups (`TestInputBusReleaseOwnedOnlyReleasesHeldKeys`).
4. **Pipeline `on_error` masking failures as task completion**: Missing bounty board / ESC Page 2 timeout / unreadable stamina must propagate failure via `FalseAction` or explicit error return, never silently exiting main loop as Completed (`TestProjectAndPipelineNoErrorMasking`).
5. **Coffeehouse `spend_remaining` (`清光行程`, Issue #9) with 50 balance and 2-cost Peak stage**: Must enter stage when `balance >= actual_stage_cost`, disable free-time refill, count runs only after settlement + hall return, and stop cleanly when `balance < next_cost` (`TestCoffeehouseSpendRemainingDrainsUntilInsufficient`).

---

### Task 1: Pure Hand-Authored PI v2, Cascading Options, Native `Keymap.json` & Schema Toolchain (Track A1)

**Files:**

- Delete: `tools/ifgen/`, `tools/configgen/`, `config/registry.toml`, `internal/catalog/builtin.go`, `internal/catalog/compiler.go`, `scripts/resgate.py`, `scripts/gen_architecture_map.py`, `scripts/gen_topology_docs.py`, `ARCHITECTURE_MAP.md`
- Create: `assets/tasks/pretasks/LaunchGamePC.json`, `assets/tasks/setting/Keymap.json`, `assets/tasks/setting/Combat.json`, `assets/tasks/preset/{DailyRoutine.json,Minigames.json,Prologue.json}`, `assets/tasks/{StartGame,CloseGame,ReturnMainWorld,ClaimMail,ClaimEstate,ClaimEvents,ClaimTodo,ClaimPass,ClaimMilestones,PublishNewspaper,GiftAccomplices,TradePortBuy,Coffeehouse,ScarletGambit,CombatStamina,RunBounties,RunHilbert,PrologueAssist}.json`, `tools/schema/{interface.schema.json,interface_import.schema.json,pipeline.schema.json,custom.action.schema.json,custom.recognition.schema.json}`, `tools/validate_schema.py`, `package.json`, `.prettierrc.mjs`, `.vscode/settings.json`
- Modify: `assets/interface.json`, `assets/locales/interface/{zh_cn.json,en_us.json}`, `maatools.config.mts`

- [ ] **Step 1: Write schema & PI v2 validation tests** verifying zero Chinese filenames under `assets/tasks/`, cascading `cases[].option` on `CombatStamina`/`Coffeehouse`/`ScarletGambit`/`LaunchGamePC`, native `hotkey` definitions in `assets/tasks/setting/Keymap.json`, strict foreground controllers on 3D tasks, `SendMessageWithWindowPos` on `Win32-Background`, and `100%` i18n `$` key coverage.
- [ ] **Step 2: Author pure JSONC `assets/interface.json`, `assets/tasks/**/*.json`, `locales`, `maatools.config.mts`, and `tools/validate_schema.py`**.
- [ ] **Step 3: Run `uv run python tools/validate_schema.py` and verify 0 errors.**

### Task 2: `MaaEnd`-Style `Interface/Scene*.json` + `SceneManager/__ScenePrivate*.json` & Domain Pipeline Fixes (Track A2)

**Files:**

- Create: `assets/resource/base/pipeline/Interface/{Scene.json,InScene.json,AutoFight.json}`, `assets/resource/base/pipeline/SceneManager/{SceneCommon.json,SceneLogin.json,SceneMenu.json}`
- Modify: `assets/resource/base/pipeline/navigation/scene/scene.json`, `assets/resource/base/pipeline/lifecycle/boot.json`, `assets/resource/base/pipeline/domains/{bounties/bounty_flow.json,combat/arena_entry.json,hilbert/hilbert_flow.json,minigames/coffeehouse/runner.json,minigames/scarlet_gambit/runner.json,minigames/scarlet_gambit/states_aux.json}`

- [ ] **Step 1: Build public `Scene*` / `InScene*` / `AutoFight` + `__AutoFightAction*` / `__NavAction*` sub-nodes** (wired to `{Keymap*.primary}`), automatic `[JumpBack]__ScenePrivateMonthlyPassClaim`, `[JumpBack]__ScenePrivateScarletIntroConfirm`, and `FalseAction` failure propagation.
- [ ] **Step 2: Fix `bounty_flow.json`, `arena_entry.json` (including Weekly Boss `永恒与瞬息` / `告别与焚毁` exit & double-ring beacon states), `coffeehouse/runner.json` (`4` runs & `spend_remaining`), and `hilbert_flow.json`.**
- [ ] **Step 3: Validate all pipeline references, `custom_action`/`custom_recognition` enums, and locale overlays via `tools/validate_schema.py`.**

### Task 3: C++20 `sp_native` Lifecycle Fix, Fast Cached-Basemap `LocateMinimapLCN`, and L0 Shared Runtime (Track B)

**Files:**

- Delete: `internal/platform/{profile_store.go,flight_recorder.go,clock.go}`, `internal/vision/{frame_bus.go,service.go,service_test.go}`, `internal/config/generated.go`
- Create: `native/sp_native/{CMakeLists.txt,include/sp_native.h,src/silver_cue.hpp,src/silver_cue.cpp,src/wasapi_loopback_win.cpp,src/spatial_locator.hpp,src/spatial_locator.cpp,src/c_api.cpp}`, `scripts/build_sp_native.py`, `internal/config/config.go`, `internal/platform/{local_state.go,focus.go,native_bridge.go,native_loader_unix.go,native_loader_windows.go,pid_windows.go,pid_other.go}`, `internal/catalog/{project.go,catalog_test.go}`, `internal/cli/project_task.go`, `internal/common/false_action.go`
- Modify: `internal/platform/{session.go,inputbus.go,viewport.go,pienv.go,win32_windows.go,win32_other.go}`, `internal/host/{runtime.go,livetask.go,sinks.go}`, `internal/cli/{root.go,dev_live.go}`, `scripts/{setup_workspace.py,bundle_release.py,verify_repo.py}`, `.github/workflows/{ci.yml,cd.yml}`

- [ ] **Step 1: Write failing Go/C++ tests** (`TestSilverCueTruth62AndLifecycle`, `TestLocateMinimapLCNCachedUnder5ms`, `TestCloneROIPreventsBufferReuseAliasing`, `TestLocalStateAtomicLockAndNoDifficultyCap`, `TestInputBusReleaseOwnedOnlyReleasesHeldKeys`, `TestViewportNoBlanketTopRightBan`, `TestProjectResolveCascadingAndHotkeys`).
- [ ] **Step 2: Implement heap-owned `ProcessAudioStreamState` in `silver_cue.cpp`, basemap-cached coarse-to-fine `spatial_locator.cpp`, MSVC-first `build_sp_native.py`, `LocalStateStore`, `CloneROI`, single `InputBus`, `EmitFocus`, `FalseAction`, `install/` workspace scripts, and real `Tasker`-backed CLI commands.**
- [ ] **Step 3: Compile `sp_native` and verify all L0/L4 unit & native benchmark tests pass.**

### Task 4: Unified Preemptive Combat Kernel, Declarative Team Schemes & 3D `FIND + TRIGGER` Navigation (Track C)

**Files:**

- Delete: `internal/c3/{corridor.go,combo_corridor_test.go}`, `internal/ariadne/{supervisor.go,supervisor_test.go}`
- Create: `internal/c3/{preempt_executor.go,find_navigator.go,silver_cue_sensor.go,combat_nav_test.go}`, `data/combat/schemes/ashley_cordelia_cynthia_tinsley.json`
- Modify: `internal/c3/{combat.go,battle_state.go,hud_sensor.go,servo.go,skills.go,actuators.go,sensors.go,minimap.go}`, `internal/ariadne/{settings_guard.go,worldmap.go,router.go}`, `internal/domain/{combat/arena.go,combat/budget.go,bounties/atoms.go,hilbert/navigation.go,hilbert/runner.go,hilbert/strategy.go,coffeehouse/models.go,coffeehouse/qte.go,scarletgambit/actions.go,prologue/gameplay.go,dailies/profile.go}`

- [ ] **Step 1: Write failing TDD tests** for single-consumer `SilverCue`/QTE preemption (canceling in-flight hold & releasing conflicting keys), `5s` HUD exit check + `PauseExitNodes` Weekly Boss victory vs alive distinction, `FIND + TRIGGER` camera-turn vs forward-progress separation, Hilbert objective-to-doorway spatial association (non-fabricated latch/lamp heading hints, `1.0s` + frame grace, `CloneROI` card highlight + active confirm button, multi-room-type quota), post-settlement budget/bounty deduction, and Coffeehouse `spend_remaining` drain loop.
- [ ] **Step 2: Implement `CombatExecutor`, `ashley_cordelia_cynthia_tinsley.json` + shared character catalog, `RunFindAndTrigger`, and domain settlement/navigation fixes.**
- [ ] **Step 3: Run `go test -count=1 ./...` across all combat, navigation, and domain packages.**

### Task 5: Cross-Track Integration, Independent Superpowers Adversarial Review & Full Verification Gate

**Files:**

- Verify whole repository (`MaaSP_Clean_1_1_0`) against `fc8ba0f`

- [ ] **Step 1: Integrate Tracks A, B, C into `MaaSP_Clean_1_1_0` and run `tools/validate_schema.py`, Prettier `maafw-sort` check, `build_sp_native.py`, 3-OS Go cross-builds, `golangci-lint`, and `go test -v -count=1 ./...` (including MaaFramework v6.0.0 C++ engine integration tests).**
- [ ] **Step 2: Generate full diff review package and dispatch independent Superpowers Reviewers (Ecosystem/PIv2/Pipeline Compliance Reviewer + C++/Go Lifecycle & Combat/Nav Reviewer); resolve every Critical/Important finding.**
- [ ] **Step 3: Package clean `MaaSilverPalace-1.1.0.zip` + updated Architecture & Migration Report and deliver with fresh verification output.**
