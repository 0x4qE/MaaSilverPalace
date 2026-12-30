package scarletgambit

import (
	"encoding/json"
	"image"
	"strings"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// NavigationAction 实现 SGNavigationAction 自定义动作，仅保留纯 Pipeline 无法表达的有状态流程核：
//   - init：解析 attach 会话配置并初始化跨局 RuntimeTracker（供手牌求解、商店估价与推图游标共享）；
//   - lobby：校验空闲行程数值下限（<20）、跨局次数统计、6 角色循环切换识别并动态覆写停机跳转；
//   - level_select：空闲行程预检、8 难度行 HSV 绿勾圆章扫描、Auto MAX 逐级回退探测与切人回退；
//   - reward_claim：幂等局数统计、推图游标推进、领奖后内联补体弹窗校验与重开/退出决策；
//   - victory_actions：胜利结算操作页（退出 / 重新挑战）决策，连续推图必退出切关、单关按局数决定重开或退出；
//   - defeat_actions：连续失败自动重试计次、单局计次与推图切人决策。
//
// 所有纯 2D 弹窗、加载、回合横幅与红藤尽头选择均已收回至原生 Pipeline 节点。
type NavigationAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	bus     *platform.InputBus
	tracker *RuntimeTracker
}

func NewNavigationAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus, tracker *RuntimeTracker) *NavigationAction {
	return &NavigationAction{cfg: cfg, paths: paths, diag: diag, bus: bus, tracker: tracker}
}

var _ maa.CustomActionRunner = (*NavigationAction)(nil)

func (a *NavigationAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	var cmdParam struct {
		Command string  `json:"command"`
		WaitS   float64 `json:"wait_s"`
	}
	if arg != nil && arg.CustomActionParam != "" {
		_ = json.Unmarshal([]byte(arg.CustomActionParam), &cmdParam)
	}

	if cmdParam.Command == "init" {
		scfg := SessionConfig{
			Difficulty:      1,
			Character:       "auto",
			Runs:            1,
			ProgressionMode: ProgressionSingle,
			SkipCleared:     true,
			FinaleMode:      "auto",
			ClaimRewards:    true,
			FreeTimeRefill:  "none",
		}
		if arg != nil {
			_ = sess.DecodeActionParams(arg, &scfg)
		}
		a.tracker.Configure(scfg)
		return true
	}

	scfg, completed, _ := a.tracker.Snapshot()
	if scfg.DryRun {
		return true
	}
	cat, err := LoadCatalog(a.paths.DataPath())
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	clickBtn := func(name string, allowRedline bool) {
		if xy, ok := cat.UI.Buttons[name]; ok {
			_ = a.bus.ClickRef(sess, xy[0], xy[1], contract.AnchorCenter, allowRedline)
		}
	}

	switch cmdParam.Command {
	case "lobby":
		a.handleLobby(sess, eng, cat, scfg, completed, clickBtn)

	case "level_select":
		a.handleLevelSelect(sess, eng, cat, scfg, clickBtn)

	case "reward_claim":
		a.handleRewardClaim(sess, eng, cat, scfg, clickBtn)

	case "victory_actions":
		a.handleVictoryActions(sess, eng, cat, scfg, clickBtn)

	case "defeat_actions":
		a.handleDefeatActions(sess, cat, scfg, clickBtn)

	default:
		a.diag.Emit("scarletgambit", "unknown_nav_command", map[string]any{"command": cmdParam.Command})
		return false
	}
	return true
}

func (a *NavigationAction) detectAndRecordCharacter(eng *vision.Engine, img *image.RGBA, cat *Catalog) {
	roi, ok := cat.UI.ROIs["lobby_deck_info"]
	if !ok {
		return
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorLeft, false)
	if err != nil {
		return
	}
	for id, spec := range cat.Characters {
		var kws []string
		for _, v := range spec.Names {
			kws = append(kws, v)
		}
		kws = append(kws, spec.Aliases...)
		if _, hit := vision.ContainsAnyNormalized(txt, kws); hit {
			a.tracker.SetDetectedCharacter(id)
			return
		}
	}
}

var romanNumerals = []string{"", "I", "II", "III", "IV", "V", "VI", "VII", "VIII"}

// HasSuspendedRunContinue 判断关卡选择底栏是否呈现未完成残局的「继续游戏」按钮。
func HasSuspendedRunContinue(barTxt string) bool {
	_, ok := vision.ContainsAnyNormalized(barTxt, platform.AllLocaleTerms("scarletgambit.continue_run"))
	return ok
}

// DifficultyButtonPoint 返回指定难度在 720p 基准坐标系下的点击坐标。
func DifficultyButtonPoint(cat *Catalog, diff int) [2]int {
	if diff >= 1 && diff <= len(cat.UI.DifficultyButtons.ExplicitPoints) {
		return cat.UI.DifficultyButtons.ExplicitPoints[diff-1]
	}
	return [2]int{
		cat.UI.DifficultyButtons.BaseX,
		cat.UI.DifficultyButtons.BaseY + (diff-1)*cat.UI.DifficultyButtons.StrideY,
	}
}

func matchesDifficultyHeader(eng *vision.Engine, img *image.RGBA, cat *Catalog, diff int) bool {
	if diff < 1 || diff >= len(romanNumerals) {
		return true
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(cat.UI.ROIs["level_select_difficulty"]), contract.AnchorRight, false)
	if err != nil {
		return true
	}
	norm := strings.ToUpper(strings.ReplaceAll(txt, " ", ""))
	want := romanNumerals[diff]
	if strings.HasSuffix(norm, want) {
		return true
	}
	for _, prefix := range eng.TermList("scarletgambit.difficulty_prefix") {
		p := strings.ToUpper(strings.ReplaceAll(prefix, " ", ""))
		if p != "" && strings.Contains(norm, p+want) {
			return true
		}
	}
	return false
}

// FullRewardFreeTimeCost 为红藤秘弈单局胜利满箱领奖（4 箱 × 5）所需空闲行程。
const FullRewardFreeTimeCost = 20

// ShouldSkipScarletEntry 依据领奖策略、补体策略与右上角空闲行程决定是否在进局前直接跳过红藤秘弈。
// 启用领奖且不允许补体（或本轮道具已耗尽）时，空闲行程不足满箱（< 20）直接跳过且保留未完成残局。
func ShouldSkipScarletEntry(scfg SessionConfig, freeTime int, hasFreeTime, refillBlocked bool) (bool, string) {
	if !scfg.ClaimRewards {
		return false, ""
	}
	if refillBlocked {
		return true, "refill_exhausted"
	}
	if IsScheduleItemRefillAllowed(scfg) {
		return false, ""
	}
	if hasFreeTime && freeTime < FullRewardFreeTimeCost {
		return true, "insufficient_freetime"
	}
	return false, ""
}

func readTopRightFreeTime(eng *vision.Engine, img *image.RGBA, cat *Catalog) (int, bool) {
	if eng == nil || img == nil || cat == nil {
		return 0, false
	}
	roi, ok := cat.UI.ROIs["lobby_free_time"]
	if !ok {
		roi = [4]int{1045, 22, 145, 38}
	}
	raw, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false)
	if err != nil {
		return 0, false
	}
	cur, _, ok := ariadne.ParseFreeTimeCounter(raw)
	return cur, ok
}

func (a *NavigationAction) handleLobby(sess *platform.Session, eng *vision.Engine, cat *Catalog, scfg SessionConfig, completed int, clickBtn func(string, bool)) {
	// 二次核验当前确实仍在大厅（避免切入关卡选择页动画期间误入 lobby 逻辑、在关卡选择页右侧空点换人按钮）。
	preImg, preErr := sess.Capture()
	if preErr == nil && IsLevelSelectTopLeft(eng, preImg, cat) {
		a.diag.Emit("scarletgambit", "lobby_abort_already_level_select", nil)
		return
	}
	if preErr == nil {
		ft, hasFT := readTopRightFreeTime(eng, preImg, cat)
		if skip, reason := ShouldSkipScarletEntry(scfg, ft, hasFT, a.tracker.IsRefillBlocked()); skip {
			a.diag.Emit("scarletgambit", "precheck_skip_insufficient_freetime", map[string]any{
				"where":          "lobby",
				"reason":         reason,
				"free_time":      ft,
				"required":       FullRewardFreeTimeCost,
				"refill_policy":  scfg.FreeTimeRefill,
				"refill_blocked": a.tracker.IsRefillBlocked(),
				"completed":      completed,
			})
			a.tracker.StopProgression()
			_ = sess.OverridePipeline(map[string]any{
				"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}},
			})
			return
		}
	}
	if scfg.ProgressionMode == ProgressionSingle {
		if completed >= scfg.Runs {
			_ = sess.OverridePipeline(map[string]any{
				"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}},
			})
			return
		}
		if scfg.Character != "" && scfg.Character != "auto" {
			_, stillLobby := a.selectLobbyCharacter(sess, eng, cat, scfg.Character)
			if !stillLobby {
				return
			}
			if img, cErr := sess.Capture(); cErr == nil {
				if cleared, total, ok := readLobbyClearedProgress(eng, img, cat); ok {
					a.tracker.SetLobbyClearedProgress(cleared, total)
				}
			}
		} else if img, cErr := sess.Capture(); cErr == nil {
			a.detectAndRecordCharacter(eng, img, cat)
			if cleared, total, ok := readLobbyClearedProgress(eng, img, cat); ok {
				a.tracker.SetLobbyClearedProgress(cleared, total)
			}
		}
		a.tracker.MarkCharacterSwitchCompleted()
		clickBtn("lobby_challenge", false)
		_ = sess.SleepInterruptible(750 * time.Millisecond)
		return
	}

	// 连续推图模式（单角色推难度 / 全角色推难度）：自动读取「已通关 N/M」与角色解锁态，跳过已全通或未解锁角色。
	for range 7 {
		if a.tracker.IsProgressionDone() {
			_ = sess.OverridePipeline(map[string]any{
				"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}},
			})
			return
		}
		targetChar := a.tracker.CurrentTargetCharacter()
		if targetChar != "" {
			found, stillLobby := a.selectLobbyCharacter(sess, eng, cat, targetChar)
			if !stillLobby {
				a.diag.Emit("scarletgambit", "lobby_left_during_char_switch", map[string]any{"character": targetChar})
				return
			}
			if !found {
				a.diag.Emit("scarletgambit", "character_not_found_skip", map[string]any{"character": targetChar})
				if !a.tracker.FinishCurrentCharacter() {
					_ = sess.OverridePipeline(map[string]any{"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}}})
					return
				}
				continue
			}
		}
		img, cErr := sess.Capture()
		if cErr == nil {
			if IsLevelSelectTopLeft(eng, img, cat) {
				return
			}
			if targetChar == "" {
				a.detectAndRecordCharacter(eng, img, cat)
			}
			if isLobbyChallengeLocked(eng, img) {
				a.diag.Emit("scarletgambit", "character_locked_skip", map[string]any{"character": targetChar})
				if !a.tracker.FinishCurrentCharacter() {
					_ = sess.OverridePipeline(map[string]any{"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}}})
					return
				}
				continue
			}
			if cleared, total, ok := readLobbyClearedProgress(eng, img, cat); ok {
				a.tracker.SetLobbyClearedProgress(cleared, total)
				if scfg.SkipCleared && cleared >= total {
					a.diag.Emit("scarletgambit", "character_all_cleared_skip", map[string]any{"character": targetChar, "cleared": cleared, "total": total})
					if !a.tracker.FinishCurrentCharacter() {
						_ = sess.OverridePipeline(map[string]any{"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}}})
						return
					}
					continue
				}
			}
		}
		a.tracker.MarkCharacterSwitchCompleted()
		clickBtn("lobby_challenge", false)
		_ = sess.SleepInterruptible(750 * time.Millisecond)
		return
	}
	_ = sess.OverridePipeline(map[string]any{"ScarletGambit_StateLobby": map[string]any{"next": []string{"ScarletGambit_Stop"}}})
}
