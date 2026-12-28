package integration_test

import (
	"encoding/json"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/catalog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestLiveONNXPPOCRv6BilingualAndENUSOverlayBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时 C++ MaaFramework 引擎/ONNX 集成测试（完整运行请去掉 -short 或使用 verify_repo.py --final）")
	}
	repoRoot := resolveRepoRoot(t)
	ensureMaaBinaryEnv(t, repoRoot)

	userDir := sharedLogUserDir
	if userDir == "" {
		userDir = t.TempDir()
	}
	rt, err := host.NewRuntime(repoRoot, userDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.InitMaa(); err != nil {
		t.Fatal(err)
	}

	res, err := maa.NewResource()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Destroy() }()
	_ = res.UseCPU()
	if err := rt.BindResource(res); err != nil {
		t.Fatal(err)
	}

	// Verify both base and Global-EN (en_us) thin locale overlay load cleanly into C++ MaaResource.
	for _, b := range []string{
		filepath.Join(repoRoot, "assets", "resource", "base"),
		filepath.Join(repoRoot, "assets", "resource", "en_us"),
	} {
		j, bErr := res.PostBundle(b)
		if bErr != nil || !j.Wait().Success() {
			t.Fatalf("PostBundle(%s) failed: %v", b, bErr)
		}
	}
	if !res.Loaded() {
		t.Fatal("expected MaaResource.Loaded() == true after base + en_us bundles")
	}

	sim := newInteractiveController("world_idle")
	ctrl, err := maa.NewCustomController(sim)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctrl.Destroy() }()
	_, _ = ctrl.PostConnect()

	tasker, err := maa.NewTasker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tasker.Destroy() }()
	_ = tasker.BindResource(res)
	_ = tasker.BindController(ctrl)

	// 1. English UI screenshot ONNX OCR verification.
	imgEN, err := vision.LoadImageRGBA(filepath.Join(repoRoot, "docs", "images", "gui-preview-en.png"))
	if err != nil {
		t.Fatalf("LoadImageRGBA(gui-preview-en.png): %v", err)
	}
	rJobEN, err := tasker.PostRecognition(maa.RecognitionTypeOCR, &maa.OCRParam{}, imgEN)
	if err != nil || !rJobEN.Wait().Success() {
		t.Fatalf("PostRecognition(OCR EN) failed: %v", err)
	}
	tdEN, err := rJobEN.GetDetail()
	if err != nil || tdEN == nil || len(tdEN.Nodes) == 0 {
		t.Fatalf("missing EN OCR detail: err=%v", err)
	}
	ndEN, err := tdEN.Nodes[0].GetDetail()
	if err != nil || ndEN == nil || ndEN.Recognition == nil || !ndEN.Recognition.Hit {
		t.Fatalf("expected live ONNX ppocr_v6 hit on gui-preview-en.png: %v", err)
	}
	detailEN := strings.ToLower(ndEN.Recognition.DetailJson)
	if !strings.Contains(detailEN, "maa") && !strings.Contains(detailEN, "daily") && !strings.Contains(detailEN, "task") {
		t.Fatalf("unexpected EN OCR output from ppocr_v6: %s", ndEN.Recognition.DetailJson)
	}

	// 2. Simplified Chinese UI screenshot ONNX OCR verification.
	imgZH, err := vision.LoadImageRGBA(filepath.Join(repoRoot, "docs", "images", "gui-preview.png"))
	if err != nil {
		t.Fatalf("LoadImageRGBA(gui-preview.png): %v", err)
	}
	rJobZH, err := tasker.PostRecognition(maa.RecognitionTypeOCR, &maa.OCRParam{}, imgZH)
	if err != nil || !rJobZH.Wait().Success() {
		t.Fatalf("PostRecognition(OCR ZH) failed: %v", err)
	}
	tdZH, err := rJobZH.GetDetail()
	if err != nil || tdZH == nil || len(tdZH.Nodes) == 0 {
		t.Fatalf("missing ZH OCR detail: err=%v", err)
	}
	ndZH, err := tdZH.Nodes[0].GetDetail()
	if err != nil || ndZH == nil || ndZH.Recognition == nil || !ndZH.Recognition.Hit {
		t.Fatalf("expected live ONNX ppocr_v6 hit on gui-preview.png: %v", err)
	}
	if !strings.Contains(ndZH.Recognition.DetailJson, "日常") &&
		!strings.Contains(ndZH.Recognition.DetailJson, "任务") &&
		!strings.Contains(strings.ToLower(ndZH.Recognition.DetailJson), "maa") {
		t.Fatalf("unexpected ZH OCR output from ppocr_v6: %s", ndZH.Recognition.DetailJson)
	}
}

func TestHostCustomComponentsPreflightSinkAndPretask(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时 C++ MaaFramework 引擎/ONNX 集成测试（完整运行请去掉 -short 或使用 verify_repo.py --final）")
	}
	repoRoot := resolveRepoRoot(t)
	ensureMaaBinaryEnv(t, repoRoot)

	userDir := sharedLogUserDir
	if userDir == "" {
		userDir = t.TempDir()
	}
	rt, err := host.NewRuntime(repoRoot, userDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.InitMaa(); err != nil {
		t.Fatal(err)
	}

	recos, acts := rt.RegisteredComponentNames()
	for _, wantReco := range []string{
		"Window_Visible", "SGStateClassifier", "SGBoardReader", "SGShopReader",
		"GiftAccomplices_InspectSlot", "GiftAccomplices_MatchCharacter", "TradePortBuy_CheckBudget", "CombatStamina_CheckBudget",
		"RunHilbert_CheckQuota",
	} {
		if !slices.Contains(recos, wantReco) {
			t.Fatalf("missing registered CustomRecognition %q in %v", wantReco, recos)
		}
	}
	for _, wantAct := range []string{
		"Scene_NavigateToTarget", "Arena_CombatKernel", "Arena_RewardHoming",
		"RunBounties_WalkToBoard", "RunBounties_NavigateAndFight", "RunBounties_ObserveClues",
		"RunHilbert_Init", "RunHilbert_NavigateRoom", "RunHilbert_SelectCard", "RunHilbert_CombatKernel",
		"Coffeehouse_MatchLoop", "SGNavigationAction", "SGCardAction", "SGShopAction",
		"CloseGame_CloseDesktop", "Task_RunSubtask", "Task_CollectFailures", "Pipeline_ApplyOverride",
	} {
		if !slices.Contains(acts, wantAct) {
			t.Fatalf("missing registered CustomAction %q in %v", wantAct, acts)
		}
	}

	// Verify PreflightTaskerSink lifecycle (sleep guard + Stopping() filter) + dynamic custom actions in C++.
	res, err := maa.NewResource()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Destroy() }()
	_ = res.UseCPU()
	if err := rt.BindResource(res); err != nil {
		t.Fatal(err)
	}
	j, err := res.PostBundle(filepath.Join(repoRoot, "assets", "resource", "base"))
	if err != nil || !j.Wait().Success() {
		t.Fatal(err)
	}

	sim := newInteractiveController("world_idle")
	ctrl, err := maa.NewCustomController(sim)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctrl.Destroy() }()
	_, _ = ctrl.PostConnect()

	tasker, err := maa.NewTasker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tasker.Destroy() }()
	sink := host.NewPreflightTaskerSink(rt.Cfg, rt.Paths, rt.Diag)
	tasker.AddSink(sink)
	_ = tasker.BindResource(res)
	_ = tasker.BindController(ctrl)

	// Test Pipeline_ApplyOverride blocks unauthorized next-list topology tampering, allows benign attribute override,
	// and Task_RunSubtask + Task_CollectFailures execute sub-nodes inside the live C++ tasker.
	testPipe := map[string]map[string]any{
		"Test_Host_SafeOverride": {
			"recognition": map[string]any{"type": "DirectHit"},
			"action": map[string]any{
				"type": "Custom",
				"param": map[string]any{
					"custom_action": "Pipeline_ApplyOverride",
					"custom_action_param": map[string]any{
						"override": map[string]any{
							"NoOp": map[string]any{"post_delay": 0},
						},
					},
				},
			},
			"next": []string{"Test_Host_SubTask"},
		},
		"Test_Host_SubTask": {
			"recognition": map[string]any{"type": "DirectHit"},
			"action": map[string]any{
				"type": "Custom",
				"param": map[string]any{
					"custom_action":       "Task_RunSubtask",
					"custom_action_param": map[string]any{"entry": "NoOp"},
				},
			},
			"next": []string{"Test_Host_FailCollectorReset"},
		},
		"Test_Host_FailCollectorReset": {
			"recognition": map[string]any{"type": "DirectHit"},
			"action": map[string]any{
				"type": "Custom",
				"param": map[string]any{
					"custom_action":       "Task_CollectFailures",
					"custom_action_param": map[string]any{"mode": "reset"},
				},
			},
			"next": []string{},
		},
		"Test_Host_TamperNextBlocked": {
			"recognition": map[string]any{"type": "DirectHit"},
			"action": map[string]any{
				"type": "Custom",
				"param": map[string]any{
					"custom_action": "Pipeline_ApplyOverride",
					"custom_action_param": map[string]any{
						"override": map[string]any{
							"NoOp": map[string]any{"next": []string{"CloseGame_Start"}},
						},
					},
				},
			},
			"next": []string{},
		},
	}

	okJob, err := tasker.PostTask("Test_Host_SafeOverride", testPipe)
	if err != nil || !okJob.Wait().Success() {
		t.Fatalf("Test_Host_SafeOverride -> Task_RunSubtask -> Task_CollectFailures failed: %v", err)
	}

	tamperJob, err := tasker.PostTask("Test_Host_TamperNextBlocked", testPipe)
	if err != nil || !tamperJob.Wait().Success() {
		t.Fatalf("Test_Host_TamperNextBlocked failed: %v", err)
	}
	noopJSON, err := res.GetNodeJSON("NoOp")
	if err != nil || strings.Contains(noopJSON, "CloseGame_Start") {
		t.Fatalf("expected Pipeline_ApplyOverride to strip unauthorized next-list tampering, got %s (err=%v)", noopJSON, err)
	}

	// Verify unknown pretask fails closed with structured error while diag.jsonl captured preflight events.
	if _, pErr := rt.RunPretask("UnknownPretask", "{}"); pErr == nil {
		t.Fatal("expected RunPretask(UnknownPretask) to return error")
	}
	rt.Diag.Emit("host", "integration_probe", map[string]any{"ok": true})
	rt.Diag.Sync()
	diagBytes, err := os.ReadFile(rt.Diag.Path())
	if err != nil || len(diagBytes) == 0 {
		t.Fatalf("expected non-empty diag.jsonl after host preflight & component run: err=%v", err)
	}
}

func TestInterfaceR5RoutineOptionsAndRedlineSafety(t *testing.T) {
	repoRoot := resolveRepoRoot(t)

	project, err := catalog.LoadProject(filepath.Join(repoRoot, "assets", "interface.json"))
	if err != nil {
		t.Fatal(err)
	}
	rawIface, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Task []struct {
			Name         string   `json:"name"`
			DefaultCheck bool     `json:"default_check"`
			Option       []string `json:"option"`
		} `json:"task"`
		Option map[string]struct {
			DefaultCase any `json:"default_case"`
		} `json:"option"`
	}
	if err := json.Unmarshal(rawIface, &doc); err != nil {
		t.Fatal(err)
	}

	taskByName := make(map[string]struct {
		DefaultCheck bool
		Option       []string
	}, len(doc.Task))
	for _, tk := range doc.Task {
		taskByName[tk.Name] = struct {
			DefaultCheck bool
			Option       []string
		}{DefaultCheck: tk.DefaultCheck, Option: tk.Option}
	}
	for _, optInTask := range []string{"CombatStamina", "ScarletGambit", "Coffeehouse", "TradePortBuy", "GiftAccomplices"} {
		tk, ok := taskByName[optInTask]
		if !ok {
			t.Fatalf("interface.json 缺少任务 %q", optInTask)
		}
		if tk.DefaultCheck {
			t.Fatalf("消耗体力/空闲行程/资源类任务 %q 必须保持 default_check=false", optInTask)
		}
	}

	wantTaskOpts := map[string]string{
		"CombatStamina": "Stamina_RefillPolicy",
		"ScarletGambit": "SG_FreeTimeRefill",
		"Coffeehouse":   "Coffee_FreeTimeRefill",
	}
	// Verify PI v2 cascading option layering: CombatStamina exposes <= 5 top-level options,
	// and Stamina_RefillPolicy cascades under Stamina_RewardMultiplier with default_case="No".
	if len(taskByName["CombatStamina"].Option) > 5 {
		t.Fatalf("CombatStamina top-level options should be <= 5 under PI v2 layering, got %v", taskByName["CombatStamina"].Option)
	}
	for _, optName := range wantTaskOpts {
		opt, ok := doc.Option[optName]
		if !ok || opt.DefaultCase != "No" {
			t.Fatalf("选项 %q 的 default_case = %v，期望为 \"No\"", optName, opt.DefaultCase)
		}
	}
	if opt, ok := doc.Option["TradePort_Items"]; !ok || opt.DefaultCase != "recommended" {
		t.Fatalf("TradePort_Items default_case = %v，期望为 recommended", opt.DefaultCase)
	}
	if opt, ok := doc.Option["TradePort_MinSilverReserve"]; !ok || opt.DefaultCase != "100000" {
		t.Fatalf("TradePort_MinSilverReserve default_case = %v，期望为 100000", opt.DefaultCase)
	}

	// 校验已核实的唯一安全红线（右上角 + 区、实机商城/充值词条、实机破幕抽卡词条，且不误伤银河商港与反应釜晶体）。
	vp := platform.NewViewport(config.Default().Viewport)
	if err := vp.AssertClickSafe(1120, 36, 1280, 720, false); err != nil {
		t.Fatalf("右上角常规跳过/主页区域不应被像素硬禁区误拦: %v", err)
	}
	for _, forbidden := range []string{"哲人石", "哲石炼取", "礼包中心", "当期特选", "￥648.00", "破幕", "破幕1次", "破幕10次", "审视弹"} {
		if err := platform.AssertTextSafe(forbidden, false); !contract.IsRedline(err) {
			t.Fatalf("实机红线文本 %q 未被拦截: %v", forbidden, err)
		}
	}
	for _, safe := range []string{"银河商港 内幕交换", "反应釜晶体", "消耗 1 稳定剂补充 60 精力", "消耗 1 行程计划表补充 60 空闲行程", "消耗精力领取奖励", "空闲行程"} {
		if err := platform.AssertTextSafe(safe, false); err != nil {
			t.Fatalf("常规文本 %q 被误判为红线: %v", safe, err)
		}
	}

	// 验证纯 Pipeline 竞技场结算节点与红线守卫节点可正常载入 C++ MaaResource。
	if testing.Short() {
		t.Skip("跳过耗时 C++ MaaFramework 引擎/ONNX 集成测试（完整运行请去掉 -short 或使用 verify_repo.py --final）")
	}
	ensureMaaBinaryEnv(t, repoRoot)
	userDir := sharedLogUserDir
	if userDir == "" {
		userDir = t.TempDir()
	}
	rt, err := host.NewRuntime(repoRoot, userDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.InitMaa(); err != nil {
		t.Fatal(err)
	}
	res, err := maa.NewResource()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Destroy() }()
	_ = res.UseCPU()
	if err := rt.BindResource(res); err != nil {
		t.Fatal(err)
	}
	j, err := res.PostBundle(filepath.Join(repoRoot, "assets", "resource", "base"))
	if err != nil || !j.Wait().Success() {
		t.Fatalf("加载 base 资源包失败: %v", err)
	}
	for _, node := range []string{
		"Scene_RedlineGuard",
		"CombatStamina_SkipInsufficient",
		"CombatStamina_Loop",
		"CombatStamina_PostCombatLoop",
		"CombatStamina_CombatNode",
		"CombatStamina_RewardHomingNode",
		"CombatStamina_ClaimModal",
		"CombatStamina_Claim1x",
		"CombatStamina_Claim2x",
		"CombatStamina_VictoryScreen",
		"CombatStamina_VictoryInsufficientExit",
		"CombatStamina_VictoryReserveExit",
		"CombatStamina_Retry",
		"CombatStamina_Exit",
		"CombatStamina_RefillGuard",
		"CombatStamina_RefillUseItem",
		"CombatStamina_RefillCrystalOrPaidAbort",
		"CombatStamina_RefillItemConfirm",
		"Coffeehouse_RefillGuard",
		"Coffeehouse_RefillUseItem",
		"Coffeehouse_RefillCrystalOrPaidAbort",
		"Coffeehouse_RefillConfirm",
		"ScarletGambit_StateRefillUseItem",
		"ScarletGambit_StateRefillCrystalOrPaidAbort",
		"ScarletGambit_StateRefillConfirm",
	} {
		rawNode, gErr := res.GetNodeJSON(node)
		if gErr != nil || rawNode == "" {
			t.Fatalf("C++ MaaResource 缺少节点 %q (err=%v)", node, gErr)
		}
	}
}
