package cli

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/gifting"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/tradeport"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
)

func validatePipelineAndLayout(rt *host.Runtime, layoutRel, pipeRel string) error {
	layoutRaw, err := os.ReadFile(filepath.Join(rt.Paths.DataPath(), layoutRel))
	if err != nil {
		return contract.WrapFault(contract.ErrResourceInvalid, "read "+layoutRel, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(layoutRaw, &obj); err != nil {
		return contract.WrapFault(contract.ErrResourceInvalid, "parse "+layoutRel, err)
	}
	pipePath := filepath.Join(rt.Paths.ResourceRoot(), "base", "pipeline", filepath.FromSlash(pipeRel))
	if _, err := os.Stat(pipePath); err != nil {
		return contract.WrapFault(contract.ErrResourceInvalid, "stat "+pipeRel, err)
	}
	return nil
}

func runNewspaperNoun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("newspaper", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "dry run")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "newspaper", nil, err)
	}
	defer rt.Close()
	if lErr := validatePipelineAndLayout(rt, filepath.Join("newspaper", "layout.json"), "domains/newspaper/newspaper_flow.json"); lErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "newspaper", nil, lErr)
	}
	if !*dryRun {
		req, e := ProjectTask(rt, "PublishNewspaper", nil, nil)
		if e != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "newspaper", nil, e)
		}
		result, e := rt.RunLiveTask(req)
		return emitResult(stdout, *asJSON, "newspaper", result, e)
	}
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "newspaper", map[string]any{
		"succeeded":   true,
		"mode":        "pure_pipeline",
		"entry":       "PublishNewspaper_Start",
		"stop_reason": "dry_run",
	}, nil)
}

// BuildGiftingChoicesAndPatch 将同谋赠礼 CLI 参数映射为任务选项与管线补丁。
func BuildGiftingChoicesAndPatch(count int, tier, target string) (map[string]any, map[string]any) {
	n := max(count, 1)
	choices := map[string]any{
		"Gifting_Tier":   strings.TrimSpace(tier),
		"Gifting_Target": strings.TrimSpace(target),
	}
	var patch map[string]any
	if n == 1 || n == 3 || n == 5 {
		choices["Gifting_Count"] = strconv.Itoa(n)
	} else {
		choices["Gifting_Count"] = "1"
		patch = map[string]any{
			"GiftAccomplices_AnotherGift": map[string]any{
				"enabled": n > 1,
				"max_hit": max(0, n-1),
			},
			"GiftAccomplices_Run": map[string]any{
				"attach": map[string]any{"count": n},
			},
		}
	}
	return choices, patch
}

func runGiftingNoun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gifting", flag.ContinueOnError)
	count := fs.Int("count", 1, "gifts to send")
	tier := fs.String("tier", "prefer_liked", "prefer_liked | low_only | high_only | any")
	target := fs.String("target", "any_liked", "any_liked | character id (e.g. ashley, cynthia_ii)")
	allowGifts := fs.Bool("allow-gifts", false, "authorize consuming bag gifts")
	dryRun := fs.Bool("dry-run", false, "dry run")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	if !*allowGifts && !*dryRun {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", nil,
			contract.NewFault(contract.ErrSafetyRedlineBlocked, "gifting consumes bag gift items; pass --allow-gifts (or --dry-run)"))
	}
	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", nil, err)
	}
	defer rt.Close()
	if _, lErr := gifting.LoadLayout(rt.Paths.DataPath()); lErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", nil, lErr)
	}
	if _, rErr := gifting.LoadCharacterRoster(rt.Paths.DataPath()); rErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", nil, rErr)
	}
	if !*dryRun {
		choices, patch := BuildGiftingChoicesAndPatch(*count, *tier, *target)
		req, e := ProjectTask(rt, "GiftAccomplices", choices, patch)
		if e != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", nil, e)
		}
		result, e := rt.RunLiveTask(req)
		return emitResult(stdout, *asJSON, "gifting", result, e)
	}
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "gifting", map[string]any{
		"succeeded":        true,
		"mode":             "pure_pipeline",
		"entry":            "GiftAccomplices_Start",
		"count":            *count,
		"tier":             *tier,
		"target":           *target,
		"target_committed": true,
		"stop_reason":      "dry_run",
	}, nil)
}

// BuildMilestonesChoices 将里程碑领奖开关映射为 ClaimMilestones 任务选项。
func BuildMilestonesChoices(reputation, exploration, stagePlan, achievements bool) map[string]any {
	scopes := make([]string, 0, 4)
	if reputation {
		scopes = append(scopes, "reputation")
	}
	if exploration {
		scopes = append(scopes, "exploration")
	}
	if stagePlan {
		scopes = append(scopes, "stage_plan")
	}
	if achievements {
		scopes = append(scopes, "achievements")
	}
	return map[string]any{"Milestones_Scopes": scopes}
}

func runMilestonesNoun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("milestones", flag.ContinueOnError)
	reputation := fs.Bool("reputation", true, "sweep reputation level rewards")
	exploration := fs.Bool("exploration", true, "sweep district exploration boxes")
	stagePlan := fs.Bool("stage-plan", true, "sweep stage plan claims")
	achievements := fs.Bool("achievements", true, "sweep achievement pillars")
	dryRun := fs.Bool("dry-run", false, "dry run")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "milestones", nil, err)
	}
	defer rt.Close()
	if lErr := validatePipelineAndLayout(rt, filepath.Join("milestones", "layout.json"), "domains/milestones/milestones_flow.json"); lErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "milestones", nil, lErr)
	}
	if !*dryRun {
		choices := BuildMilestonesChoices(*reputation, *exploration, *stagePlan, *achievements)
		req, e := ProjectTask(rt, "ClaimMilestones", choices, nil)
		if e != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "milestones", nil, e)
		}
		result, e := rt.RunLiveTask(req)
		return emitResult(stdout, *asJSON, "milestones", result, e)
	}
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "milestones", map[string]any{
		"succeeded":    true,
		"mode":         "pure_pipeline",
		"entry":        "ClaimMilestones_Start",
		"reputation":   *reputation,
		"exploration":  *exploration,
		"stage_plan":   *stagePlan,
		"achievements": *achievements,
		"stop_reason":  "dry_run",
	}, nil)
}

// BuildTradePortChoicesAndPatch 将贸易港采买白名单与银币保底映射为任务选项与补丁。
func BuildTradePortChoicesAndPatch(items []string, minReserve int) (map[string]any, map[string]any) {
	choices := map[string]any{}
	patch := map[string]any{}
	attach := map[string]any{}

	presetCases := []string{"recommended", "all_mats", "all_with_gifts", "gifts_only"}
	if len(items) == 1 && slices.Contains(presetCases, items[0]) {
		choices["TradePort_Items"] = items[0]
	} else {
		hasExp := slices.Contains(items, "exp_books")
		hasGifts := slices.Contains(items, "gifts")
		hasMats := slices.Contains(items, "reactor_crystals") || slices.Contains(items, "keys") || hasExp
		switch {
		case hasGifts && !hasMats:
			choices["TradePort_Items"] = "gifts_only"
		case hasGifts && hasMats:
			choices["TradePort_Items"] = "all_with_gifts"
		case hasExp:
			choices["TradePort_Items"] = "all_mats"
		default:
			choices["TradePort_Items"] = "recommended"
		}
		if len(items) > 0 {
			attach["items"] = items
			patch["TradePortBuy_FindMatExp"] = map[string]any{"enabled": hasExp}
			patch["TradePortBuy_TabMaterials"] = map[string]any{"enabled": hasMats}
			patch["TradePortBuy_TabGifts"] = map[string]any{"enabled": hasGifts}
		}
	}

	reserve := max(minReserve, 0)
	if reserve == 0 || reserve == 100000 || reserve == 250000 {
		choices["TradePort_MinSilverReserve"] = strconv.Itoa(reserve)
	} else {
		choices["TradePort_MinSilverReserve"] = "100000"
		attach["min_silver_reserve"] = reserve
	}
	if len(attach) > 0 {
		patch["TradePortBuy_Run"] = map[string]any{"attach": attach}
	}
	if len(patch) == 0 {
		return choices, nil
	}
	return choices, patch
}

func runTradePortNoun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tradeport", flag.ContinueOnError)
	itemsCSV := fs.String("items", "reactor_crystals,keys", "comma-separated whitelist categories")
	minReserve := fs.Int("min-reserve", 100000, "minimum Silver Coin reserve")
	allowSilver := fs.Bool("allow-silver", false, "authorize Silver Coin expenditure")
	dryRun := fs.Bool("dry-run", false, "dry run")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	if !*allowSilver && !*dryRun {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "tradeport", nil,
			contract.NewFault(contract.ErrSafetyRedlineBlocked, "tradeport spends Silver Coins; pass --allow-silver (or --dry-run)"))
	}
	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "tradeport", nil, err)
	}
	defer rt.Close()
	if _, lErr := tradeport.LoadLayout(rt.Paths.DataPath()); lErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "tradeport", nil, lErr)
	}
	var items []string
	for part := range strings.SplitSeq(*itemsCSV, ",") {
		if t := strings.TrimSpace(part); t != "" {
			items = append(items, t)
		}
	}
	if !*dryRun {
		choices, patch := BuildTradePortChoicesAndPatch(items, *minReserve)
		req, e := ProjectTask(rt, "TradePortBuy", choices, patch)
		if e != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "tradeport", nil, e)
		}
		result, e := rt.RunLiveTask(req)
		return emitResult(stdout, *asJSON, "tradeport", result, e)
	}
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "tradeport", map[string]any{
		"succeeded":          true,
		"mode":               "pure_pipeline",
		"entry":              "TradePortBuy_Start",
		"items":              items,
		"min_silver_reserve": *minReserve,
		"stop_reason":        "dry_run",
	}, nil)
}
