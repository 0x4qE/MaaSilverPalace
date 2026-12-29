package c3

import (
	"image"
	"strings"
	"time"
)

// PauseExitKind classifies exit/pause/cutscene states cleanly without spamming slow OCR.
type PauseExitKind string

const (
	ExitNone         PauseExitKind = "none"
	ExitVictory      PauseExitKind = "victory"
	ExitCutsceneWait PauseExitKind = "cutscene_wait"
	ExitPauseResume  PauseExitKind = "pause_resume"
	ExitDefeat       PauseExitKind = "defeat"
	ExitTimeout      PauseExitKind = "timeout"
)

// PauseExitDecision holds the ExitGuard's verdict for the current frame.
type PauseExitDecision struct {
	Kind           PauseExitKind
	Node           string // e.g. "Combat_VictoryBanner", "Arena_BossCompleteBanner"
	ShouldPressESC bool
	PauseLockTimer bool
	RanOCR         bool
	Detail         string
}

// ExitGuardConfig tunes throttled exit checks following the MaaEnd autofight.go model.
type ExitGuardConfig struct {
	ActiveHUDOCRInterval time.Duration // default: 5s while combat HUD is visible
	CutsceneOCRInterval  time.Duration // default: 450ms while HUD is persistently absent (>= HUDFlickerFrames)
	HUDFlickerFrames     int           // default: 3 frames to ignore post-switch flicker
	MaxCutsceneWait      time.Duration // default: 12s before considering HUD loss abnormal
}

// DefaultExitGuardConfig returns MaaEnd-aligned throttled exit guard settings.
func DefaultExitGuardConfig() ExitGuardConfig {
	return ExitGuardConfig{
		ActiveHUDOCRInterval: 5 * time.Second,
		CutsceneOCRInterval:  450 * time.Millisecond,
		HUDFlickerFrames:     3,
		MaxCutsceneWait:      12 * time.Second,
	}
}

// PauseExitCheckFunc runs lightweight/OCR inspection for PauseExitNodes only when due.
type PauseExitCheckFunc func(img *image.RGBA, inFightSpace bool) (PauseExitKind, string)

// Weekly boss / combat victory phrases matched by ClassifyPauseExitText.
var (
	weeklyBossTitles = []string{"永恒与瞬息", "告别与焚毁"}
	victoryPhrases   = []string{"历练完成", "历练成功", "战斗胜利", "挑战成功", "VICTORY", "TRIAL COMPLETE", "CHALLENGE COMPLETE"}
	defeatPhrases    = []string{"挑战失败", "历练失败", "队伍全灭", "DEFEAT", "FAILED"}
	pausePhrases     = []string{"继续", "RESUME", "CONTINUE"}
)

// ClassifyPauseExitText maps OCR text from PauseExitNodes to a canonical PauseExitKind and node name.
func ClassifyPauseExitText(text string) (PauseExitKind, string) {
	t := strings.TrimSpace(text)
	if t == "" {
		return ExitNone, ""
	}
	upper := strings.ToUpper(t)
	for _, title := range weeklyBossTitles {
		if strings.Contains(t, title) {
			for _, vp := range victoryPhrases {
				if strings.Contains(t, vp) || strings.Contains(upper, vp) {
					return ExitVictory, "Arena_BossCompleteBanner"
				}
			}
		}
	}
	for _, vp := range victoryPhrases {
		if strings.Contains(t, vp) || strings.Contains(upper, vp) {
			if strings.Contains(t, "历练完成") || strings.Contains(t, "历练成功") {
				return ExitVictory, "Arena_BossCompleteBanner"
			}
			return ExitVictory, "Combat_VictoryBanner"
		}
	}
	for _, dp := range defeatPhrases {
		if strings.Contains(t, dp) || strings.Contains(upper, dp) {
			return ExitDefeat, "Combat_DefeatBanner"
		}
	}
	for _, pp := range pausePhrases {
		if strings.Contains(t, pp) || strings.Contains(upper, pp) {
			return ExitPauseResume, "Combat_PauseMenu"
		}
	}
	return ExitNone, ""
}

// ExitGuard implements MaaEnd-style throttled exit recognition and Weekly Boss state separation:
//   - While combat HUD is active (inFightSpace == true), fallback exit OCR runs at most once per 5s.
//   - When combat HUD hides for 1-2 frames (post-switch flicker), never press ESC or abort.
//   - When combat HUD hides >= flickerFrames, immediately check PauseExitNodes to distinguish
//     (a) Boss kill / victory banner -> stop combat & transition to reward homing,
//     (b) Cutscene / phase transition (<= 12s, no victory banner) -> pause lock timer, no ESC,
//     (c) Pause menu ("继续") -> resume/exit cleanly,
//     (d) Real combat timeout while boss HP/HUD still active -> fail honestly.
type ExitGuard struct {
	cfg             ExitGuardConfig
	lastActiveOCR   time.Time
	lastCutsceneOCR time.Time
	hudMissStreak   int
	hudHiddenSince  time.Time
}

func NewExitGuard(cfg ExitGuardConfig) *ExitGuard {
	def := DefaultExitGuardConfig()
	if cfg.ActiveHUDOCRInterval <= 0 {
		cfg.ActiveHUDOCRInterval = def.ActiveHUDOCRInterval
	}
	if cfg.CutsceneOCRInterval <= 0 {
		cfg.CutsceneOCRInterval = def.CutsceneOCRInterval
	}
	if cfg.HUDFlickerFrames <= 0 {
		cfg.HUDFlickerFrames = def.HUDFlickerFrames
	}
	if cfg.MaxCutsceneWait <= 0 {
		cfg.MaxCutsceneWait = def.MaxCutsceneWait
	}
	return &ExitGuard{cfg: cfg}
}

func (g *ExitGuard) Reset() {
	g.lastActiveOCR = time.Time{}
	g.lastCutsceneOCR = time.Time{}
	g.hudMissStreak = 0
	g.hudHiddenSince = time.Time{}
}

func (g *ExitGuard) HUDMissStreak() int { return g.hudMissStreak }

// ArmActiveAt marks combat entry at now so active-HUD fallback exit OCR waits a full 5s interval instead of firing on tick 0.
func (g *ExitGuard) ArmActiveAt(now time.Time) {
	g.lastActiveOCR = now
	g.lastCutsceneOCR = time.Time{}
	g.hudMissStreak = 0
	g.hudHiddenSince = time.Time{}
}

// Evaluate inspects one combat tick without running slow 430ms OCR every frame.
func (g *ExitGuard) Evaluate(
	now time.Time,
	inFightSpace bool,
	deadlineReached bool,
	img *image.RGBA,
	checkFn PauseExitCheckFunc,
) PauseExitDecision {
	if inFightSpace {
		g.hudMissStreak = 0
		g.hudHiddenSince = time.Time{}
		g.lastCutsceneOCR = time.Time{}

		// Throttle fallback exit OCR during active HUD to once per ActiveHUDOCRInterval (5s).
		if checkFn != nil && (g.lastActiveOCR.IsZero() || now.Sub(g.lastActiveOCR) >= g.cfg.ActiveHUDOCRInterval) {
			g.lastActiveOCR = now
			if kind, node := checkFn(img, true); kind != ExitNone {
				return PauseExitDecision{
					Kind:           kind,
					Node:           node,
					ShouldPressESC: false,
					RanOCR:         true,
					Detail:         "active_hud_throttled_check",
				}
			}
			if deadlineReached {
				return PauseExitDecision{
					Kind:   ExitTimeout,
					RanOCR: true,
					Detail: "timeout_while_hud_active",
				}
			}
			return PauseExitDecision{Kind: ExitNone, RanOCR: true, Detail: "hud_active_continue"}
		}

		if deadlineReached {
			return PauseExitDecision{
				Kind:   ExitTimeout,
				RanOCR: false,
				Detail: "timeout_while_hud_active",
			}
		}
		return PauseExitDecision{Kind: ExitNone, RanOCR: false, Detail: "throttled_skip"}
	}

	// HUD is absent: track streak and timestamp.
	g.hudMissStreak++
	if g.hudHiddenSince.IsZero() {
		g.hudHiddenSince = now
	}

	// Ignore brief 1-2 frame post-switch HUD flicker completely (never press ESC).
	if g.hudMissStreak < g.cfg.HUDFlickerFrames {
		return PauseExitDecision{
			Kind:           ExitNone,
			ShouldPressESC: false,
			PauseLockTimer: true,
			RanOCR:         false,
			Detail:         "hud_flicker_guard",
		}
	}

	// Check PauseExitNodes immediately on cutscene entry, then throttle by CutsceneOCRInterval (450ms)
	// so 15ms combat ticks never spam cross-IPC OCR during up to 12s cutscenes.
	ranOCR := false
	if checkFn != nil && (g.lastCutsceneOCR.IsZero() || now.Sub(g.lastCutsceneOCR) >= g.cfg.CutsceneOCRInterval) {
		g.lastCutsceneOCR = now
		ranOCR = true
		if kind, node := checkFn(img, false); kind != ExitNone {
			return PauseExitDecision{
				Kind:           kind,
				Node:           node,
				ShouldPressESC: false,
				RanOCR:         true,
				Detail:         "pause_exit_node_hit",
			}
		}
	}

	// Cutscene / phase transition: <= 12s with no victory banner -> wait without pressing ESC.
	hiddenDur := now.Sub(g.hudHiddenSince)
	if hiddenDur <= g.cfg.MaxCutsceneWait {
		return PauseExitDecision{
			Kind:           ExitCutsceneWait,
			ShouldPressESC: false,
			PauseLockTimer: true,
			RanOCR:         ranOCR,
			Detail:         "cutscene_or_phase_transition",
		}
	}

	if deadlineReached {
		return PauseExitDecision{
			Kind:           ExitTimeout,
			ShouldPressESC: false,
			RanOCR:         ranOCR,
			Detail:         "timeout_after_hud_absent",
		}
	}

	return PauseExitDecision{
		Kind:           ExitNone,
		ShouldPressESC: false,
		RanOCR:         ranOCR,
		Detail:         "hud_absent_beyond_cutscene_window",
	}
}
