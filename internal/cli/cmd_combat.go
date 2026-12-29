package cli

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/combat"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
)

// runCombatNoun 处理历练、悬赏与希尔伯特旅馆命令行入口。
func runCombatNoun(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitResult(stderr, false, "combat", nil, contract.NewFault(contract.ErrConfigInvalid, "expected: list | run | bounties | hilbert"))
	}
	verb := args[0]
	rest := args[1:]
	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(stderr, false, "combat."+verb, nil, err)
	}
	defer rt.Close()

	switch verb {
	case "list":
		return runCombatList(rt, rest, stdout, stderr)

	case "run":
		fs := flag.NewFlagSet("combat run", flag.ContinueOnError)
		category := fs.String("category", "daily_prep", "trial category")
		stage := fs.String("stage", "auto", "stage id")
		maxRuns := fs.Int("max-runs", 8, "max runs")
		minReserve := fs.Int("min-reserve", 0, "minimum stamina reserve")
		mult := fs.Int("reward-multiplier", 2, "1 or 2")
		mainDPS := fs.Int("main-dps-slot", 0, "main DPS party slot 1..4")
		allowStamina := fs.Bool("allow-stamina", false, "authorize stamina expenditure")
		dryRun := fs.Bool("dry-run", false, "dry run")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		if !*allowStamina && !*dryRun {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.run", nil,
				contract.NewFault(contract.ErrSafetyRedlineBlocked, "stamina combat requires --allow-stamina (or --dry-run)"))
		}
		cat, cErr := combat.LoadCatalog(rt.Paths.DataPath())
		if cErr != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.run", nil, cErr)
		}
		p := combat.DefaultRunParams(rt.Cfg.Safety)
		p.Category = *category
		p.StageID = *stage
		p.MaxRuns = *maxRuns
		p.MinStaminaReserve = *minReserve
		p.RewardMultiplier = *mult
		p.MainDPSSlot = *mainDPS
		p.DryRun = *dryRun
		if !*dryRun {
			choices := BuildCombatStaminaChoices(cat, *category, *stage, *mult)
			patch := map[string]any{
				"CombatStamina_CombatNode": map[string]any{
					"attach": map[string]any{
						"max_runs":            *maxRuns,
						"min_stamina_reserve": *minReserve,
						"main_dps_slot":       *mainDPS,
					},
				},
				"CombatStamina_Retry": map[string]any{
					"enabled": *maxRuns > 1,
					"max_hit": max(0, *maxRuns-1),
				},
			}
			req, e := ProjectTask(rt, "CombatStamina", choices, patch)
			if e != nil {
				return emitResult(stdout, *asJSON, "combat.run", nil, e)
			}
			result, e := rt.RunLiveTask(req)
			return emitResult(stdout, *asJSON, "combat.run", result, e)
		}
		res, rErr := combat.RunBoundedArena(nil, rt.Bus, cat, p)
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.run", res, rErr)

	case "bounties":
		fs := flag.NewFlagSet("combat bounties", flag.ContinueOnError)
		smallOnly := fs.Bool("small-only", false, "run small clue/combat nodes only")
		maxBounties := fs.Int("max-bounties", 3, "max big bounties")
		dryRun := fs.Bool("dry-run", false, "dry run")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		if lErr := validatePipelineAndLayout(rt, filepath.Join("bounties", "layout.json"), "domains/bounties/bounty_flow.json"); lErr != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.bounties", nil, lErr)
		}
		scope := "all"
		if *smallOnly {
			scope = "small_only"
		}
		if !*dryRun {
			choices := map[string]any{"Bounty_Scope": scope}
			req, e := ProjectTask(rt, "RunBounties", choices, map[string]any{"RunBounties_Run": map[string]any{"attach": map[string]any{"max_bounties": *maxBounties}}})
			if e != nil {
				return emitResult(stdout, *asJSON, "combat.bounties", nil, e)
			}
			result, e := rt.RunLiveTask(req)
			return emitResult(stdout, *asJSON, "combat.bounties", result, e)
		}
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.bounties", map[string]any{
			"succeeded":    true,
			"mode":         "pure_pipeline",
			"entry":        "RunBounties_Start",
			"scope":        scope,
			"max_bounties": *maxBounties,
			"stop_reason":  "dry_run",
		}, nil)

	case "hilbert":
		fs := flag.NewFlagSet("combat hilbert", flag.ContinueOnError)
		tier := fs.Int("tier", 1, "hotel tier 1..3")
		diff := fs.Int("difficulty", 1, "difficulty 1..4")
		maxRooms := fs.Int("max-rooms", 3, "max rooms")
		dryRun := fs.Bool("dry-run", false, "dry run")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		if lErr := validatePipelineAndLayout(rt, filepath.Join("hilbert", "layout.json"), "domains/hilbert/hilbert_flow.json"); lErr != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.hilbert", nil, lErr)
		}
		if !*dryRun {
			choices := map[string]any{
				"Hilbert_Tier":       strconv.Itoa(*tier),
				"Hilbert_Difficulty": strconv.Itoa(*diff),
				"Hilbert_MaxRooms":   strconv.Itoa(*maxRooms),
			}
			req, e := ProjectTask(rt, "RunHilbert", choices, nil)
			if e != nil {
				return emitResult(stdout, *asJSON, "combat.hilbert", nil, e)
			}
			result, e := rt.RunLiveTask(req)
			return emitResult(stdout, *asJSON, "combat.hilbert", result, e)
		}
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.hilbert", map[string]any{
			"succeeded":   true,
			"mode":        "pure_pipeline",
			"entry":       "RunHilbert_Start",
			"tier":        *tier,
			"difficulty":  *diff,
			"max_rooms":   *maxRooms,
			"stop_reason": "dry_run",
		}, nil)

	default:
		return emitResult(stderr, false, "combat."+verb, nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown combat subcommand %q", verb)))
	}
}

var combatStageOptionByCategory = map[string]string{
	"daily_prep":        "Stamina_Stage_DailyPrep",
	"potential_explore": "Stamina_Stage_Potential",
	"equipment_prep":    "Stamina_Stage_Equipment",
	"skill_accum":       "Stamina_Stage_Skill",
	"major_case_review": "Stamina_Stage_WeeklyBoss",
}

// BuildCombatStaminaChoices 将 CLI 的分类、关卡与倍率参数映射为 CombatStamina 任务选项表。
func BuildCombatStaminaChoices(cat *combat.Catalog, category, stage string, mult int) map[string]any {
	resolvedCategory := strings.TrimSpace(category)
	resolvedStage := strings.TrimSpace(stage)
	if resolvedStage == "" || strings.EqualFold(resolvedStage, "auto") {
		resolvedStage = "auto"
	}
	if cat != nil {
		if strings.EqualFold(resolvedCategory, "build_target") || strings.EqualFold(resolvedStage, "build_target") {
			resolvedCategory = "build_target"
		} else if resolvedStage != "auto" {
			if st, ok := cat.FindStage(resolvedCategory, resolvedStage); ok {
				resolvedCategory = st.CategoryID
				resolvedStage = st.ID
			} else if c, ok := cat.FindCategory(resolvedCategory); ok {
				resolvedCategory = c.ID
			}
		} else if c, ok := cat.FindCategory(resolvedCategory); ok {
			resolvedCategory = c.ID
		}
	}
	multCase := map[int]string{0: "no_claim", 1: "x1_30", 2: "x2_60"}[mult]
	choices := map[string]any{
		"Stamina_Category":         resolvedCategory,
		"Stamina_RewardMultiplier": multCase,
	}
	if stageOpt, ok := combatStageOptionByCategory[resolvedCategory]; ok {
		choices[stageOpt] = resolvedStage
	}
	return choices
}
