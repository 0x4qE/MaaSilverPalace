package combat

import (
	"fmt"
	"image"
	"path/filepath"
	"sync"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type RunParams struct {
	Enabled                   bool     `json:"enabled"`
	Category                  string   `json:"category"`
	StageID                   string   `json:"stage_id"`
	CombatMode                string   `json:"combat_mode"`
	SquadCharacters           []string `json:"squad_characters,omitempty"`
	LowHPSwapSlot             int      `json:"low_hp_swap_slot"`
	MaxRuns                   int      `json:"max_runs"`
	MinStaminaReserve         int      `json:"min_stamina_reserve"`
	UseSettingsGuard          bool     `json:"use_settings_guard"`
	RestoreSettingsOnExit     bool     `json:"restore_settings_on_exit"`
	SimplifiedCombat          bool     `json:"simplified_combat"`
	MinimapLockNorth          bool     `json:"minimap_lock_north"`
	AllowWeeklyWithoutRewards bool     `json:"allow_weekly_without_rewards"`
	CombatTimeoutS            float64  `json:"combat_timeout_s"`
	MaxDefeats                int      `json:"max_defeats"`
	AttackHoldMs              int      `json:"attack_hold_ms"`
	AttackBursts              int      `json:"attack_bursts"`
	IncludeSkill              bool     `json:"include_skill"`
	IncludeUltimate           bool     `json:"include_ultimate"`
	RewardMultiplier          int      `json:"reward_multiplier"`
	RefillPolicy              string   `json:"refill_policy"`
	ClaimRewards              bool     `json:"claim_rewards"`
	MainDPSSlot               int      `json:"main_dps_slot"`
	DryRun                    bool     `json:"dry_run"`
	InitialStamina            *int     `json:"initial_stamina,omitempty"`
	WeeklyAttemptsRemaining   *int     `json:"weekly_attempts_remaining,omitempty"`
}

func DefaultRunParams(safety config.SafetyConfig) RunParams {
	return RunParams{
		Enabled:               true,
		Category:              "daily_prep",
		StageID:               "fund_raising",
		CombatMode:            string(c3.CombatModeSimplifiedAssist),
		MaxRuns:               1,
		MinStaminaReserve:     safety.DefaultMinStaminaReserve,
		UseSettingsGuard:      true,
		RestoreSettingsOnExit: true,
		SimplifiedCombat:      true,
		MinimapLockNorth:      true,
		CombatTimeoutS:        150.0,
		MaxDefeats:            2,
		AttackHoldMs:          70,
		AttackBursts:          4,
		IncludeSkill:          true,
		IncludeUltimate:       true,
		RewardMultiplier:      1,
		RefillPolicy:          "none",
		ClaimRewards:          true,
		MainDPSSlot:           1,
	}
}

type RunResult struct {
	Succeeded     bool   `json:"succeeded"`
	StageID       string `json:"stage_id"`
	RunsCompleted int    `json:"runs_completed"`
	Defeats       int    `json:"defeats"`
	StopReason    string `json:"stop_reason,omitempty"`
}

const rewardBookMarkerRel = "stamina/reward_book_marker.png"

// RunBoundedArena validates stamina trial parameters, weekly/stamina reserves, and dry-run plans.
// Live trials execute via the declarative CombatStamina pipeline (Arena_CombatKernel + Arena_RewardHoming).
func RunBoundedArena(sess *platform.Session, _ *platform.InputBus, cat *Catalog, p RunParams) (RunResult, error) {
	if !p.Enabled {
		return RunResult{Succeeded: true, StopReason: "disabled"}, nil
	}
	stage, ok := cat.FindStage(p.Category, p.StageID)
	if !ok {
		return RunResult{}, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown stamina stage %q (category %q)", p.StageID, p.Category))
	}
	mult := max(min(p.RewardMultiplier, 2), 1)
	costPerRun := stage.StaminaCost * mult
	if costPerRun <= 0 && sess != nil {
		costPerRun = sess.Config().Safety.SingleTrialMinStamina * mult
	}
	if stage.WeeklyRewardLimit != nil && p.WeeklyAttemptsRemaining != nil && *p.WeeklyAttemptsRemaining <= 0 && !p.AllowWeeklyWithoutRewards {
		return RunResult{Succeeded: true, StageID: stage.ID, StopReason: "weekly_limit_exhausted"}, nil
	}
	if p.InitialStamina != nil && *p.InitialStamina-costPerRun < p.MinStaminaReserve {
		return RunResult{Succeeded: true, StageID: stage.ID, StopReason: "stamina_reserve_guard"}, nil
	}
	if p.DryRun {
		return RunResult{Succeeded: true, StageID: stage.ID, StopReason: "dry_run"}, nil
	}
	return RunResult{}, contract.NewFault(contract.ErrConfigInvalid, "live stamina trials must execute via the CombatStamina pipeline entry")
}

type ArenaUISpec struct {
	ROIs        map[string][4]int              `json:"rois"`
	ClickPoints map[string][2]int              `json:"click_points"`
	OCRKeywords map[string]map[string][]string `json:"ocr_keywords"`
}

func (a ArenaUISpec) Keywords(key string) []string {
	return platform.MergeLocaleTerms(a.OCRKeywords[key])
}

// CheckArenaTerminal 根据历练横幅、领奖弹窗、暂停标题与大世界 HUD 判定竞技场战斗终态。
func CheckArenaTerminal(eng *vision.Engine, frame *image.RGBA, arenaUI ArenaUISpec) (c3.CombatOutcome, bool) {
	if frame == nil || eng == nil {
		return "", false
	}
	pauseROI := arenaUI.ROIs["pause_title"]
	if pauseROI[2] <= 0 || pauseROI[3] <= 0 {
		pauseROI = [4]int{540, 255, 200, 50}
	}
	if hasAnyTerm(eng, frame, pauseROI, arenaUI.Keywords("paused")) {
		return c3.CombatPaused, true
	}
	if hasAnyTerm(eng, frame, arenaUI.ROIs["banner"], arenaUI.Keywords("defeat")) {
		return c3.CombatDefeat, true
	}
	if isClaimRewardsModal(eng, frame, arenaUI) ||
		hasAnyTerm(eng, frame, arenaUI.ROIs["banner"], arenaUI.Keywords("victory")) ||
		hasAnyTerm(eng, frame, arenaUI.ROIs["settlement_actions"], arenaUI.Keywords("retry")) ||
		hasAnyTerm(eng, frame, arenaUI.ROIs["interact_prompt"], arenaUI.Keywords("reward_beacon_interact")) ||
		hasAnyTermAt(eng, frame, arenaUI.ROIs["combat_objective"], contract.AnchorLeft, arenaUI.Keywords("victory")) {
		return c3.CombatVictory, true
	}
	if hasAnyTermAt(eng, frame, arenaUI.ROIs["world_hud"], contract.AnchorRight, arenaUI.Keywords("world_idle")) &&
		!hasAnyTermAt(eng, frame, arenaUI.ROIs["combat_objective"], contract.AnchorLeft, arenaUI.Keywords("combat_active")) {
		return c3.CombatVictory, true
	}
	return "", false
}

func runArenaCombatKernel(sess *platform.Session, eng *vision.Engine, kernel *c3.CombatKernel, avatarMatcher *vision.AvatarMatcher, squadRoles []c3.SquadSlotRole, mainDPSCharID string, arenaUI ArenaUISpec, p RunParams) (c3.CombatOutcome, error) {
	mode := c3.CombatMode(p.CombatMode)
	if mode == "" {
		if p.SimplifiedCombat {
			mode = c3.CombatModeSimplifiedAssist
		} else {
			mode = c3.CombatModeClassicRotation
		}
	}
	var diag *platform.DiagStream
	if sess != nil {
		diag = sess.Diag()
	}
	cue := c3.StartLiveSilverCueSensor(sess)
	if cue != nil {
		defer cue.Close()
	}
	span := platform.StartPerfSpan(diag, "combat.arena_kernel")
	out, err := kernel.Run(sess, c3.CombatKernelConfig{
		Timeout:         time.Duration(max(p.CombatTimeoutS, 20.0) * float64(time.Second)),
		Mode:            mode,
		ArenaMinimap:    true,
		MainDPSSlot:     p.MainDPSSlot,
		MainDPSCharID:   mainDPSCharID,
		LowHPSwapSlot:   p.LowHPSwapSlot,
		SquadRoles:      squadRoles,
		AvatarMatcher:   avatarMatcher,
		AttackHoldMs:    p.AttackHoldMs,
		AttackBursts:    p.AttackBursts,
		IncludeSkill:    p.IncludeSkill,
		IncludeUltimate: p.IncludeUltimate,
		SilverCue:       cue,
		Diag:            diag,
		CheckTerminal: func(frame *image.RGBA, _ int) (c3.CombatOutcome, bool) {
			return CheckArenaTerminal(eng, frame, arenaUI)
		},
	})
	resLabel := string(out)
	if err != nil {
		resLabel = "error"
	}
	span.End(resLabel)
	return out, err
}

func maybeDetectSquad(eng *vision.Engine, img *image.RGBA, matcher *vision.AvatarMatcher, reg *ProfileRegistry, lay c3.Layout, arenaUI ArenaUISpec, p *RunParams, squadRoles *[]c3.SquadSlotRole, mainDPSCharID *string) {
	if matcher == nil {
		return
	}
	if !hasAnyTermAt(eng, img, arenaUI.ROIs["world_hud"], contract.AnchorRight, arenaUI.Keywords("world_idle")) &&
		!hasAnyTermAt(eng, img, arenaUI.ROIs["combat_hud"], contract.AnchorRight, arenaUI.Keywords("combat_active")) {
		return
	}
	matches := c3.ScanSquadWheel(img, matcher, lay)
	var prios map[string]int
	if reg != nil {
		prios = reg.CarryPriorities()
	}
	plan := c3.AnalyzeSquad(matches, prios)
	if p.MainDPSSlot <= 0 && plan.MainDPSSlot >= 1 && plan.MainDPSSlot <= 4 {
		p.MainDPSSlot = plan.MainDPSSlot
	}
	if p.MainDPSSlot >= 1 && p.MainDPSSlot <= 4 && matches[p.MainDPSSlot-1].Hit {
		*mainDPSCharID = matches[p.MainDPSSlot-1].CharID
	} else if plan.MainDPSCharID != "" {
		*mainDPSCharID = plan.MainDPSCharID
	}
	var slots4 [4]string
	hitCnt := 0
	for i, m := range matches {
		if i < 4 && m.Hit && m.CharID != "" {
			slots4[i] = m.CharID
			hitCnt++
		}
	}
	if eng != nil && eng.Session() != nil && eng.Session().Paths().UserDataDir != "" {
		store := platform.NewLocalStateStore(eng.Session().Paths().UserDataDir)
		if hitCnt == 4 {
			_ = store.SetConfirmedTeam(slots4, p.MainDPSSlot)
		} else if st, lErr := store.Load(); lErr == nil && st.ConfirmedTeam.Slots[0] != "" {
			slots4 = st.ConfirmedTeam.Slots
			hitCnt = 4
		}
	}
	if len(*squadRoles) == 0 && reg != nil {
		ids := make([]string, 0, 4)
		for _, id := range slots4 {
			if id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			*squadRoles = reg.BuildSquadRoles(ids)
			if p.LowHPSwapSlot <= 0 {
				p.LowHPSwapSlot = FirstSustainSlot(*squadRoles)
			}
		}
	}
}

func isClaimRewardsModal(eng *vision.Engine, img *image.RGBA, arenaUI ArenaUISpec) bool {
	if !hasAnyTerm(eng, img, arenaUI.ROIs["settlement_actions"], arenaUI.Keywords("claim_rewards")) {
		return false
	}
	if hasAnyTerm(eng, img, arenaUI.ROIs["interact_prompt"], arenaUI.Keywords("reward_beacon_interact")) {
		return false
	}
	if txt, err := eng.OCRText(img, contract.RectFromArray(arenaUI.ROIs["reward_modal_stamina"]), contract.AnchorRight, false); err == nil {
		if _, _, hasModalStam := ParseStaminaCounter(txt); hasModalStam {
			return true
		}
	}
	return hasAnyTerm(eng, img, arenaUI.ROIs["settlement_actions"], arenaUI.Keywords("claim_exclude"))
}

func hasAnyTerm(eng *vision.Engine, img *image.RGBA, roi [4]int, terms []string) bool {
	return hasAnyTermAt(eng, img, roi, contract.AnchorCenter, terms)
}

func hasAnyTermAt(eng *vision.Engine, img *image.RGBA, roi [4]int, anchor contract.AnchorMode, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), anchor, false)
	if err != nil {
		return false
	}
	_, ok := vision.ContainsAnyNormalized(txt, terms)
	return ok
}

func runRewardBookHomingOnce(sess *platform.Session, _ *vision.Engine, homing *c3.WorldMarkerHomingSkill, arenaUI ArenaUISpec) (bool, error) {
	return homing.Run(sess, c3.HomingOptions{
		MarkerTemplateRel:       rewardBookMarkerRel,
		InteractROI:             contract.RectFromArray(arenaUI.ROIs["interact_prompt"]),
		InteractAnchor:          contract.AnchorCenter,
		InteractTerms:           arenaUI.OCRKeywords["reward_beacon_interact"],
		FloatingROI:             contract.Rect{},
		StepHoldMs:              360,
		MaxSteps:                42,
		MaxConsecutiveMisses:    12,
		RequireGoldRing:         false,
		SearchYawOnMiss:         true,
		DisableVault:            true,
		FallbackMobiusBillboard: true,
	})
}

// ArenaCombatKernelAction 为纯 Pipeline 历练流程提供 Arena_CombatKernel 自定义动作入口。
type ArenaCombatKernelAction struct {
	cfg             config.Snapshot
	paths           platform.Paths
	diag            *platform.DiagStream
	bus             *platform.InputBus
	sgMu            sync.Mutex
	sgVerifiedUntil time.Time
	sgLockNorth     bool
	sgSimplified    bool
	sgCombatMode    string
}

func NewArenaCombatKernelAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *ArenaCombatKernelAction {
	return &ArenaCombatKernelAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*ArenaCombatKernelAction)(nil)

func (a *ArenaCombatKernelAction) isSettingsGuardRecentlyVerified(now time.Time, lockNorth, simplified bool, combatMode string) bool {
	a.sgMu.Lock()
	defer a.sgMu.Unlock()
	return now.Before(a.sgVerifiedUntil) &&
		a.sgLockNorth == lockNorth &&
		a.sgSimplified == simplified &&
		a.sgCombatMode == combatMode
}

func (a *ArenaCombatKernelAction) markSettingsGuardVerified(now time.Time, lockNorth, simplified bool, combatMode string) {
	a.sgMu.Lock()
	defer a.sgMu.Unlock()
	a.sgVerifiedUntil = now.Add(5 * time.Minute)
	a.sgLockNorth = lockNorth
	a.sgSimplified = simplified
	a.sgCombatMode = combatMode
}

func (a *ArenaCombatKernelAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	params := DefaultRunParams(a.cfg.Safety)
	_ = sess.DecodeActionParams(arg, &params)
	if params.DryRun {
		return true
	}
	cat, err := LoadCatalog(a.paths.DataPath())
	if err != nil {
		a.diag.Emit("combat", "catalog_error", map[string]any{"err": err.Error()})
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	arenaUI := cat.UILayout.ArenaUI

	var frame *image.RGBA
	if captured, capErr := sess.Capture(); capErr == nil {
		frame = captured
	}

	var sg *ariadne.SettingsGuard
	var snap ariadne.SettingsSnapshot
	sgApplied := false
	if params.UseSettingsGuard && frame != nil &&
		!a.isSettingsGuardRecentlyVerified(time.Now(), params.MinimapLockNorth, params.SimplifiedCombat, params.CombatMode) &&
		hasAnyTermAt(eng, frame, arenaUI.ROIs["world_hud"], contract.AnchorRight, arenaUI.Keywords("world_idle")) {
		sg, _ = ariadne.NewSettingsGuard()
		if sg != nil {
			snap, _ = sg.Apply(eng, a.bus, params.MinimapLockNorth, params.SimplifiedCombat, params.CombatMode)
			sgApplied = true
			if snap.Captured && !snap.MinimapChanged && !snap.CombatChanged && len(snap.AssistsWereOff) == 0 {
				a.markSettingsGuardVerified(time.Now(), params.MinimapLockNorth, params.SimplifiedCombat, params.CombatMode)
			}
			if refreshed, capErr := sess.Capture(); capErr == nil {
				frame = refreshed
			}
		}
	}
	defer func() {
		if sgApplied && params.RestoreSettingsOnExit && sg != nil {
			sg.Restore(eng, a.bus, snap, params.MinimapLockNorth, params.SimplifiedCombat)
		}
	}()

	lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, sess.Config().C3, lay)
	compass := c3.NewCompassSensor(lay)
	radar := c3.NewRadarSensor(lay)
	servo := c3.NewCameraServo(act, compass, sess.Config().C3.Camera, sess.Paths().UserDataDir)
	kernel := c3.NewCombatKernel(act, c3.NewQTESensor(eng, lay), radar, servo, sess.Config().C3.Combat)

	var squadRoles []c3.SquadSlotRole
	reg, _ := LoadProfiles(a.paths.DataPath())
	if reg != nil && len(params.SquadCharacters) > 0 {
		squadRoles = reg.BuildSquadRoles(params.SquadCharacters)
		if params.LowHPSwapSlot <= 0 {
			params.LowHPSwapSlot = FirstSustainSlot(squadRoles)
		}
	}
	avatarMatcher, _ := vision.LoadAvatarMatcher(filepath.Join(a.paths.ResourceRoot(), "base", "image", "avatars"))
	mainDPSCharID := ""
	if frame != nil {
		maybeDetectSquad(eng, frame, avatarMatcher, reg, lay, arenaUI, &params, &squadRoles, &mainDPSCharID)
	}

	outcome, kErr := runArenaCombatKernel(sess, eng, kernel, avatarMatcher, squadRoles, mainDPSCharID, arenaUI, params)
	a.diag.Emit("combat", "arena_kernel_finished", map[string]any{
		"stage":   params.StageID,
		"outcome": outcome,
		"err":     errMsg(kErr),
	})
	return kErr == nil && outcome == c3.CombatVictory
}

// ArenaRewardHomingAction 为战后 3D 奖励书寻路交互提供 Arena_RewardHoming 自定义动作入口。
type ArenaRewardHomingAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream
	bus   *platform.InputBus
}

func NewArenaRewardHomingAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *ArenaRewardHomingAction {
	return &ArenaRewardHomingAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*ArenaRewardHomingAction)(nil)

func (a *ArenaRewardHomingAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	params := DefaultRunParams(a.cfg.Safety)
	_ = sess.DecodeActionParams(arg, &params)
	if params.DryRun {
		return true
	}
	cat, err := LoadCatalog(a.paths.DataPath())
	if err != nil {
		a.diag.Emit("combat", "catalog_error", map[string]any{"err": err.Error()})
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	arenaUI := cat.UILayout.ArenaUI
	span := platform.StartPerfSpan(a.diag, "combat.reward_homing")

	lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, sess.Config().C3, lay)
	servo := c3.NewCameraServo(act, c3.NewCompassSensor(lay), sess.Config().C3.Camera, sess.Paths().UserDataDir)
	homing := c3.NewWorldMarkerHomingSkill(eng, act, servo, sess.Config().C3)

	for attempt := range 3 {
		if sess.Stopping() {
			span.End("stopped")
			return false
		}
		if img, cErr := sess.Capture(); cErr == nil {
			if isClaimRewardsModal(eng, img, arenaUI) {
				span.End("claim_modal_open", map[string]any{"attempt": attempt})
				return true
			}
			if hasAnyTerm(eng, img, arenaUI.ROIs["interact_prompt"], arenaUI.Keywords("reward_beacon_interact")) {
				_ = act.TapInteract(sess)
				_ = sess.SleepInterruptible(900 * time.Millisecond)
				span.End("interacted_direct", map[string]any{"attempt": attempt})
				return true
			}
		}
		homed, hErr := runRewardBookHomingOnce(sess, eng, homing, arenaUI)
		if hErr != nil {
			span.End("error", map[string]any{"attempt": attempt})
			return false
		}
		if homed {
			_ = sess.SleepInterruptible(900 * time.Millisecond)
			span.End("homed", map[string]any{"attempt": attempt})
			a.diag.Emit("combat", "reward_homing_finished", map[string]any{"homed": true, "attempts": attempt + 1})
			return true
		}
		_ = act.TapInteract(sess)
		_ = sess.SleepInterruptible(500 * time.Millisecond)
	}
	span.End("exhausted")
	a.diag.Emit("combat", "reward_homing_finished", map[string]any{"homed": false})
	return false
}

func errMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
