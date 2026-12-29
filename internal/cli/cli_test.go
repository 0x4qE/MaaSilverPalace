package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/catalog"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/combat"
)

func TestCLIJSONEnvelopeExitCodesAndRedlines(t *testing.T) {
	userDir := t.TempDir()
	t.Setenv("PI_USER_DATA_DIR", userDir)
	tmpProfile := filepath.Join(t.TempDir(), "daily_profile.json")

	cases := []struct {
		name     string
		args     []string
		wantExit int
		wantJSON bool
		wantSub  string
	}{
		{
			name:     "version_flag",
			args:     []string{"--version"},
			wantExit: contract.ExitOK,
			wantSub:  "maasp",
		},
		{
			name:     "help_flag",
			args:     []string{"--help"},
			wantExit: contract.ExitOK,
			wantSub:  "Usage:",
		},
		{
			name:     "daily_inspect_json",
			args:     []string{"daily", "inspect", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  `"command": "daily.inspect"`,
		},
		{
			name:     "daily_init_profile_json",
			args:     []string{"daily", "init-profile", "--json", tmpProfile},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  `"ok": true`,
		},
		{
			name:     "daily_plan_filtered_json",
			args:     []string{"daily", "plan", "--tasks", "mail,estate,todo", "--return-world", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  "ClaimMail_Start",
		},
		{
			name:     "game_goto_dry_run_scarlet_gambit",
			args:     []string{"game", "goto", "--dry-run", "--json", "scarlet-gambit"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  "sp://minigame/scarlet_gambit",
		},
		{
			name:     "game_observe_bilibili_json",
			args:     []string{"game", "observe", "--channel", "bilibili_cn", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  "bilibili_cn",
		},
		{
			name:     "combat_list_24_stages_json",
			args:     []string{"combat", "list", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  "fund_raising",
		},
		{
			name:     "combat_bounties_dry_run",
			args:     []string{"combat", "bounties", "--dry-run", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  "dry_run",
		},
		{
			name:     "combat_hilbert_dry_run",
			args:     []string{"combat", "hilbert", "--dry-run", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  `"ok": true`,
		},
		{
			name:     "scarlet_gambit_redline_blocks_unapproved_free_time",
			args:     []string{"minigame", "scarlet-gambit", "--claim-rewards", "--json"},
			wantExit: contract.ExitRedline,
			wantJSON: true,
			wantSub:  string(contract.ErrSafetyRedlineBlocked),
		},
		{
			name:     "coffeehouse_redline_blocks_unapproved_free_time",
			args:     []string{"minigame", "coffeehouse", "--claim-rewards", "--json"},
			wantExit: contract.ExitRedline,
			wantJSON: true,
			wantSub:  string(contract.ErrSafetyRedlineBlocked),
		},
		{
			name:     "combat_run_redline_blocks_unapproved_stamina",
			args:     []string{"combat", "run", "--category", "daily_prep", "--stage", "fund_raising", "--json"},
			wantExit: contract.ExitRedline,
			wantJSON: true,
			wantSub:  string(contract.ErrSafetyRedlineBlocked),
		},
		{
			name:     "newspaper_dry_run_json",
			args:     []string{"newspaper", "--dry-run", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  `"dry_run"`,
		},
		{
			name:     "milestones_dry_run_json",
			args:     []string{"milestones", "--dry-run", "--json"},
			wantExit: contract.ExitOK,
			wantJSON: true,
			wantSub:  `"dry_run"`,
		},
		{
			name:     "gifting_redline_blocks_unapproved_gifts",
			args:     []string{"gifting", "--json"},
			wantExit: contract.ExitRedline,
			wantJSON: true,
			wantSub:  string(contract.ErrSafetyRedlineBlocked),
		},
		{
			name:     "tradeport_redline_blocks_unapproved_silver",
			args:     []string{"tradeport", "--json"},
			wantExit: contract.ExitRedline,
			wantJSON: true,
			wantSub:  string(contract.ErrSafetyRedlineBlocked),
		},
		{
			name:     "unknown_top_command",
			args:     []string{"nonexistent-noun", "verb"},
			wantExit: contract.ExitUsage,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var outBuf, errBuf bytes.Buffer
			code := Execute(tc.args, &outBuf, &errBuf)
			if code != tc.wantExit {
				t.Fatalf("Execute(%v) exit = %d, want %d\nstdout=%s\nstderr=%s", tc.args, code, tc.wantExit, outBuf.String(), errBuf.String())
			}
			combined := outBuf.String() + errBuf.String()
			if tc.wantSub != "" && !strings.Contains(combined, tc.wantSub) {
				t.Fatalf("Execute(%v) output missing %q:\n%s", tc.args, tc.wantSub, combined)
			}
			if tc.wantJSON {
				var parsed map[string]any
				if err := json.Unmarshal(outBuf.Bytes(), &parsed); err != nil {
					t.Fatalf("invalid JSON envelope on stdout: %v\nraw=%s", err, outBuf.String())
				}
			}
		})
	}
}

func TestBuildCombatStaminaChoicesResolvesCategoryStageOptions(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	cat, err := combat.LoadCatalog(filepath.Join(repoRoot, "data"))
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}
	doc, err := catalog.LoadProject(filepath.Join(repoRoot, "assets", "interface.json"))
	if err != nil {
		t.Fatalf("LoadProject failed: %v", err)
	}

	cases := []struct {
		name         string
		category     string
		stage        string
		mult         int
		wantCategory string
		wantStageOpt string
		wantStageVal string
		wantCatNode  string
	}{
		{
			name:         "daily_prep_specific_stage",
			category:     "daily_prep",
			stage:        "fund_raising",
			mult:         2,
			wantCategory: "daily_prep",
			wantStageOpt: "Stamina_Stage_DailyPrep",
			wantStageVal: "fund_raising",
			wantCatNode:  "CombatStamina_CatDailyPrep",
		},
		{
			name:         "potential_explore_specific_stage",
			category:     "potential_explore",
			stage:        "burn_experiment",
			mult:         1,
			wantCategory: "potential_explore",
			wantStageOpt: "Stamina_Stage_Potential",
			wantStageVal: "burn_experiment",
			wantCatNode:  "CombatStamina_CatPotentialExplore",
		},
		{
			name:         "equipment_stage_infers_category_over_default",
			category:     "daily_prep",
			stage:        "wolf_king_hunt",
			mult:         2,
			wantCategory: "equipment_prep",
			wantStageOpt: "Stamina_Stage_Equipment",
			wantStageVal: "wolf_king_hunt",
			wantCatNode:  "CombatStamina_CatEquipmentPrep",
		},
		{
			name:         "skill_accum_specific_stage",
			category:     "skill_accum",
			stage:        "hero_path",
			mult:         2,
			wantCategory: "skill_accum",
			wantStageOpt: "Stamina_Stage_Skill",
			wantStageVal: "hero_path",
			wantCatNode:  "CombatStamina_CatSkillAccum",
		},
		{
			name:         "weekly_boss_alias_and_stage",
			category:     "weekly_boss",
			stage:        "eternity_and_instant",
			mult:         2,
			wantCategory: "major_case_review",
			wantStageOpt: "Stamina_Stage_WeeklyBoss",
			wantStageVal: "eternity_and_instant",
			wantCatNode:  "CombatStamina_CatMajorCaseReview",
		},
		{
			name:         "category_auto_stage",
			category:     "potential_explore",
			stage:        "auto",
			mult:         1,
			wantCategory: "potential_explore",
			wantStageOpt: "Stamina_Stage_Potential",
			wantStageVal: "auto",
			wantCatNode:  "CombatStamina_CatPotentialExplore",
		},
		{
			name:         "build_target_no_stage_option",
			category:     "build_target",
			stage:        "auto",
			mult:         0,
			wantCategory: "build_target",
			wantStageOpt: "",
			wantStageVal: "",
			wantCatNode:  "CombatStamina_BuildTargetEntry",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			choices := buildCombatStaminaChoices(cat, tc.category, tc.stage, tc.mult)
			if _, stale := choices["Stamina_Stage"]; stale {
				t.Fatalf("obsolete option key Stamina_Stage must not be set: %+v", choices)
			}
			if choices["Stamina_Category"] != tc.wantCategory {
				t.Fatalf("Stamina_Category = %v, want %q", choices["Stamina_Category"], tc.wantCategory)
			}
			if tc.wantStageOpt != "" {
				if choices[tc.wantStageOpt] != tc.wantStageVal {
					t.Fatalf("%s = %v, want %q", tc.wantStageOpt, choices[tc.wantStageOpt], tc.wantStageVal)
				}
			}

			entry, okCtrl, overrides, err := doc.ResolveTask("CombatStamina", "Win32-Front", "CN", choices)
			if err != nil || entry != "CombatStamina_Start" || !okCtrl {
				t.Fatalf("ResolveTask(CombatStamina) failed: entry=%q okCtrl=%v err=%v", entry, okCtrl, err)
			}
			if overrides[tc.wantCatNode].(map[string]any)["enabled"] != true {
				t.Fatalf("expected %s enabled=true, got %+v", tc.wantCatNode, overrides[tc.wantCatNode])
			}
			attach := overrides["CombatStamina_CombatNode"].(map[string]any)["attach"].(map[string]any)
			if attach["category"] != tc.wantCategory {
				t.Fatalf("attach.category = %v, want %q", attach["category"], tc.wantCategory)
			}
			if tc.wantStageVal != "" && attach["stage_id"] != tc.wantStageVal {
				t.Fatalf("attach.stage_id = %v, want %q", attach["stage_id"], tc.wantStageVal)
			}
		})
	}
}

func TestDailyPlanPresetsResolveWithoutKeymapPlaceholders(t *testing.T) {
	t.Setenv("PI_USER_DATA_DIR", t.TempDir())
	for _, preset := range []string{"daily", "minigames"} {
		t.Run(preset, func(t *testing.T) {
			var outBuf, errBuf bytes.Buffer
			code := Execute([]string{"daily", "plan", "--preset", preset, "--json"}, &outBuf, &errBuf)
			if code != contract.ExitOK {
				t.Fatalf("daily plan --preset %s exited %d: stdout=%s stderr=%s", preset, code, outBuf.String(), errBuf.String())
			}
			out := outBuf.String()
			if strings.Contains(out, "{Keymap") {
				t.Fatalf("daily plan --preset %s contains unresolved Keymap placeholder:\n%s", preset, out)
			}
			if strings.Contains(out, "SG_ReorderInformants") {
				t.Fatalf("daily plan --preset %s still references SG_ReorderInformants:\n%s", preset, out)
			}
		})
	}
}

func TestFeatureCLITaskProjectionAndRemovedCompileInterface(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	doc, err := catalog.LoadProject(filepath.Join(repoRoot, "assets", "interface.json"))
	if err != nil {
		t.Fatalf("LoadProject failed: %v", err)
	}

	// Verify removed dev compile-interface is rejected as unknown subcommand.
	var outBuf, errBuf bytes.Buffer
	if code := Execute([]string{"dev", "compile-interface"}, &outBuf, &errBuf); code != contract.ExitUsage {
		t.Fatalf("expected dev compile-interface exit %d, got %d (out=%s err=%s)", contract.ExitUsage, code, outBuf.String(), errBuf.String())
	}

	// Verify removed options are absent from loaded PI document.
	for _, removed := range []string{"StartGame_LaunchMode", "Newspaper_Strategy", "SG_ReorderInformants"} {
		if _, exists := doc.Option[removed]; exists {
			t.Fatalf("removed option %q should not exist in assets/interface.json", removed)
		}
	}

	// Verify PublishNewspaper, GiftAccomplices, ClaimMilestones, and TradePortBuy project cleanly.
	if entry, _, _, err := doc.ResolveTask("PublishNewspaper", "Win32-Background", "CN", nil); err != nil || entry != "PublishNewspaper_Start" {
		t.Fatalf("ResolveTask(PublishNewspaper) failed: entry=%q err=%v", entry, err)
	}

	gChoices, gPatch := buildGiftingChoicesAndPatch(2, "high_only", "ashley")
	gEntry, _, gOv, err := doc.ResolveTask("GiftAccomplices", "Win32-Background", "CN", gChoices)
	if err != nil || gEntry != "GiftAccomplices_Start" {
		t.Fatalf("ResolveTask(GiftAccomplices) failed: entry=%q err=%v", gEntry, err)
	}
	catalog.MergeOverrides(gOv, gPatch)
	if gOv["GiftAccomplices_Run"].(map[string]any)["attach"].(map[string]any)["count"] != 2 {
		t.Fatalf("expected custom gifting count=2 override, got %+v", gOv["GiftAccomplices_Run"])
	}

	mChoices := buildMilestonesChoices(false, true, false, true)
	mEntry, _, mOv, err := doc.ResolveTask("ClaimMilestones", "Win32-Background", "CN", mChoices)
	if err != nil || mEntry != "ClaimMilestones_Start" {
		t.Fatalf("ResolveTask(ClaimMilestones) failed: entry=%q err=%v", mEntry, err)
	}
	if mOv["ClaimMilestones_ReputationEntry"].(map[string]any)["enabled"] != false ||
		mOv["ClaimMilestones_ExplorationEntry"].(map[string]any)["enabled"] != true ||
		mOv["ClaimMilestones_AchievementsEntry"].(map[string]any)["enabled"] != true {
		t.Fatalf("unexpected ClaimMilestones scope overrides: %+v", mOv)
	}

	tpChoices, tpPatch := buildTradePortChoicesAndPatch([]string{"reactor_crystals", "keys", "gifts"}, 150000)
	tpEntry, _, tpOv, err := doc.ResolveTask("TradePortBuy", "Win32-Background", "CN", tpChoices)
	if err != nil || tpEntry != "TradePortBuy_Start" {
		t.Fatalf("ResolveTask(TradePortBuy) failed: entry=%q err=%v", tpEntry, err)
	}
	catalog.MergeOverrides(tpOv, tpPatch)
	tpAttach := tpOv["TradePortBuy_Run"].(map[string]any)["attach"].(map[string]any)
	if tpAttach["min_silver_reserve"] != 150000 {
		t.Fatalf("expected custom min_silver_reserve=150000, got %+v", tpAttach)
	}
}
