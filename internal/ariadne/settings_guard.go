package ariadne

import (
	_ "embed"
	"encoding/json"
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

//go:embed settings_layout.json
var embeddedSettingsJSON []byte

type SettingsLayout struct {
	VK struct {
		Esc  int `json:"esc"`
		Prev int `json:"prev"`
		Next int `json:"next"`
	} `json:"vk"`
	EscSettingsGearXY     [2]int              `json:"esc_settings_gear_xy"`
	EscSettingsGearAnchor contract.AnchorMode `json:"esc_settings_gear_anchor"`
	HomeExitXY            [2]int              `json:"home_exit_xy"`
	HomeExitAnchor        contract.AnchorMode `json:"home_exit_anchor"`
	TabHeaderROI          [4]int              `json:"tab_header_roi"`
	TabHeaderAnchor       contract.AnchorMode `json:"tab_header_anchor"`
	EscMenuROI            [4]int              `json:"esc_menu_roi"`
	Timings               struct {
		ExitSettleMs      int `json:"exit_settle_ms"`
		DropdownSettleMs  int `json:"dropdown_settle_ms"`
		EscFadeMs         int `json:"esc_fade_ms"`
		EscPollMs         int `json:"esc_poll_ms"`
		EscReadySettleMs  int `json:"esc_ready_settle_ms"`
		GearOpenMs        int `json:"gear_open_ms"`
		GearPollMs        int `json:"gear_poll_ms"`
		TabStepMs         int `json:"tab_step_ms"`
		OpenPollAttempts  int `json:"open_poll_attempts"`
		GearClickAttempts int `json:"gear_click_attempts"`
	} `json:"timings"`
	EscMenuTerms map[string][]string `json:"esc_menu_terms"`
	Tabs         []struct {
		Index    int                 `json:"index"`
		ID       string              `json:"id"`
		Keywords map[string][]string `json:"keywords"`
	} `json:"tabs"`
	MinimapLock   DropdownSettingSpec `json:"minimap_lock"`
	CombatMode    DropdownSettingSpec `json:"combat_mode"`
	CombatAssists CombatAssistsSpec   `json:"combat_assists"`
}

type CombatAssistsSpec struct {
	TabIndex    int                 `json:"tab_index"`
	ScanROI     [4]int              `json:"scan_roi"`
	ScanAnchor  contract.AnchorMode `json:"scan_anchor"`
	StateX      int                 `json:"state_x"`
	StateW      int                 `json:"state_w"`
	StateH      int                 `json:"state_h"`
	ToggleX     int                 `json:"toggle_x"`
	StateAnchor contract.AnchorMode `json:"state_anchor"`
	OffTerms    map[string][]string `json:"off_terms"`
	Items       []struct {
		ID       string              `json:"id"`
		Keywords map[string][]string `json:"keywords"`
	} `json:"items"`
}

type DropdownSettingSpec struct {
	TabIndex           int                            `json:"tab_index"`
	ValueROI           [4]int                         `json:"value_roi"`
	Anchor             contract.AnchorMode            `json:"anchor"`
	DropdownXY         [2]int                         `json:"dropdown_xy"`
	OptionViewXY       [2]int                         `json:"option_view_xy,omitempty"`
	OptionNorthXY      [2]int                         `json:"option_north_xy,omitempty"`
	OptionClassicXY    [2]int                         `json:"option_classic_xy,omitempty"`
	OptionSimplifiedXY [2]int                         `json:"option_simplified_xy,omitempty"`
	Keywords           map[string]map[string][]string `json:"keywords"`
}

type SettingsSnapshot struct {
	HasMinimap     bool
	WasNorthLocked bool
	MinimapChanged bool
	HasCombat      bool
	WasSimplified  bool
	AssistsWereOff map[string]bool
	Captured       bool
	CombatChanged  bool
}

// SettingsGuard traverses the 9-tab circular Settings ring to enforce and optionally restore
// locked-north minimap, simplified combat mode, and Tab 7's 4 built-in combat assists.
type SettingsGuard struct {
	layout     SettingsLayout
	captureFn  func() (*image.RGBA, error)
	tapKeyFn   func(vk int) error
	clickRefFn func(x, y int, anchor contract.AnchorMode, allowRedline bool) error
	sleepFn    func(time.Duration) error
	nowFn      func() time.Time
}

func NewSettingsGuard() (*SettingsGuard, error) {
	var lay SettingsLayout
	if err := json.Unmarshal(embeddedSettingsJSON, &lay); err != nil {
		return nil, err
	}
	return &SettingsGuard{layout: lay}, nil
}

func (sg *SettingsGuard) Apply(eng *vision.Engine, bus *platform.InputBus, lockNorth, simplified bool, combatMode ...string) (SettingsSnapshot, error) {
	var snap SettingsSnapshot
	sess := eng.Session()
	poll := time.Duration(max(sess.Config().Input.PollIntervalMs, 1)) * time.Millisecond
	if err := sg.openSettings(eng, bus); err != nil {
		return snap, err
	}
	tm := sg.layout.Timings
	defer sg.exitSettings(sess, bus, tm.ExitSettleMs)

	if lockNorth && sg.navigateToTab(eng, bus, sg.layout.MinimapLock.TabIndex, poll) == nil {
		img, _ := sess.Capture()
		ml := sg.layout.MinimapLock
		_, _, isLocked := eng.MatchKeywords(img, contract.RectFromArray(ml.ValueROI), ml.Anchor, ml.Keywords["lock_direction"])
		_, _, isView := eng.MatchKeywords(img, contract.RectFromArray(ml.ValueROI), ml.Anchor, ml.Keywords["lock_player_view"])
		snap.HasMinimap, snap.WasNorthLocked = isLocked || isView, isLocked
		if snap.HasMinimap && !snap.WasNorthLocked {
			sg.selectDropdown(sess, bus, ml.DropdownXY, ml.OptionNorthXY, ml.Anchor, tm.DropdownSettleMs)
			snap.MinimapChanged = true
		}
	}
	manageCombat := simplified || len(combatMode) > 0
	if manageCombat && sg.navigateToTab(eng, bus, sg.layout.CombatMode.TabIndex, poll) == nil {
		img, _ := sess.Capture()
		cm := sg.layout.CombatMode
		_, _, isSimp := eng.MatchKeywords(img, contract.RectFromArray(cm.ValueROI), cm.Anchor, cm.Keywords["simplified"])
		_, _, isClassic := eng.MatchKeywords(img, contract.RectFromArray(cm.ValueROI), cm.Anchor, cm.Keywords["classic"])
		snap.HasCombat, snap.WasSimplified = isSimp || isClassic, isSimp
		if snap.HasCombat && snap.WasSimplified != simplified {
			target := cm.OptionClassicXY
			if simplified {
				target = cm.OptionSimplifiedXY
			}
			sg.selectDropdown(sess, bus, cm.DropdownXY, target, cm.Anchor, tm.DropdownSettleMs)
			snap.CombatChanged = true
		}
		if simplified {
			snap.AssistsWereOff = sg.syncCombatAssists(eng, bus, nil, tm.DropdownSettleMs)
		}
	}
	snap.Captured = true
	if sess != nil && sess.Paths().UserDataDir != "" {
		store := platform.NewLocalStateStore(sess.Paths().UserDataDir)
		_, _ = store.Update(func(st *platform.LocalState) error {
			if snap.HasMinimap {
				v := lockNorth
				st.VerifiedSettings.NorthLocked = &v
			}
			if snap.HasCombat {
				v := simplified
				st.VerifiedSettings.SimplifiedCombat = &v
			}
			return nil
		})
	}
	return snap, nil
}

func (sg *SettingsGuard) Restore(eng *vision.Engine, bus *platform.InputBus, snap SettingsSnapshot, lockNorth, simplified bool) {
	needMinimap := lockNorth && snap.MinimapChanged && snap.HasMinimap && !snap.WasNorthLocked
	needCombat := snap.CombatChanged || (simplified && len(snap.AssistsWereOff) > 0)
	if !snap.Captured || (!needMinimap && !needCombat) {
		return
	}
	sess := eng.Session()
	poll := time.Duration(max(sess.Config().Input.PollIntervalMs, 1)) * time.Millisecond
	var store *platform.LocalStateStore
	if sess != nil && sess.Paths().UserDataDir != "" {
		store = platform.NewLocalStateStore(sess.Paths().UserDataDir)
	}
	if sg.openSettings(eng, bus) != nil {
		if store != nil {
			_ = store.ClearVerifiedSettings()
		}
		return
	}
	tm := sg.layout.Timings
	defer sg.exitSettings(sess, bus, tm.ExitSettleMs)

	if needMinimap && sg.navigateToTab(eng, bus, sg.layout.MinimapLock.TabIndex, poll) == nil {
		ml := sg.layout.MinimapLock
		sg.selectDropdown(sess, bus, ml.DropdownXY, ml.OptionViewXY, ml.Anchor, tm.DropdownSettleMs)
	}
	if needCombat && sg.navigateToTab(eng, bus, sg.layout.CombatMode.TabIndex, poll) == nil {
		if len(snap.AssistsWereOff) > 0 {
			_ = sg.syncCombatAssists(eng, bus, snap.AssistsWereOff, tm.DropdownSettleMs)
		}
		if snap.CombatChanged {
			cm := sg.layout.CombatMode
			target := cm.OptionClassicXY
			if snap.WasSimplified {
				target = cm.OptionSimplifiedXY
			}
			sg.selectDropdown(sess, bus, cm.DropdownXY, target, cm.Anchor, tm.DropdownSettleMs)
		}
	}
	if store != nil {
		_, _ = store.Update(func(st *platform.LocalState) error {
			if needMinimap {
				v := snap.WasNorthLocked
				st.VerifiedSettings.NorthLocked = &v
			}
			if needCombat && snap.CombatChanged {
				v := snap.WasSimplified
				st.VerifiedSettings.SimplifiedCombat = &v
			}
			return nil
		})
	}
}

func (sg *SettingsGuard) selectDropdown(sess *platform.Session, bus *platform.InputBus, dropXY, optXY [2]int, anchor contract.AnchorMode, settleMs int) {
	_ = bus.ClickRef(sess, dropXY[0], dropXY[1], anchor, false)
	_ = sess.SleepInterruptible(time.Duration(settleMs) * time.Millisecond)
	_ = bus.ClickRef(sess, optXY[0], optXY[1], anchor, false)
	_ = sess.SleepInterruptible(time.Duration(settleMs) * time.Millisecond)
}

func (sg *SettingsGuard) exitSettings(sess *platform.Session, bus *platform.InputBus, settleMs int) {
	_ = bus.ClickRef(sess, sg.layout.HomeExitXY[0], sg.layout.HomeExitXY[1], sg.layout.HomeExitAnchor, true)
	_ = sess.SleepInterruptible(time.Duration(settleMs) * time.Millisecond)
}

// syncCombatAssists enables off assists when restoreFilter == nil, or restores previously-off assists when non-nil.
func (sg *SettingsGuard) syncCombatAssists(eng *vision.Engine, bus *platform.InputBus, restoreFilter map[string]bool, settleMs int) map[string]bool {
	spec := sg.layout.CombatAssists
	if len(spec.Items) == 0 {
		return nil
	}
	sess := eng.Session()
	img, err := sess.Capture()
	if err != nil || img == nil {
		return nil
	}
	lines, err := eng.OCR(img, contract.RectFromArray(spec.ScanROI), spec.ScanAnchor, false)
	if err != nil || len(lines) == 0 {
		return nil
	}
	turnedOn := map[string]bool{}
	scaleY := sess.Viewport().ScaleY(img.Bounds().Dy())
	for _, item := range spec.Items {
		if restoreFilter != nil && !restoreFilter[item.ID] {
			continue
		}
		terms := eng.Locales().Terms(item.Keywords)
		for _, ln := range lines {
			if _, ok := vision.ContainsAnyNormalized(ln.Text, terms); !ok {
				continue
			}
			refY := int(float64(ln.Box.Center().Y) / scaleY)
			if restoreFilter == nil {
				stROI := contract.Rect{X: spec.StateX, Y: refY - spec.StateH/2, W: spec.StateW, H: spec.StateH}
				if _, _, isOff := eng.MatchKeywords(img, stROI, spec.StateAnchor, spec.OffTerms); !isOff {
					break
				}
				turnedOn[item.ID] = true
			}
			_ = bus.ClickRef(sess, spec.ToggleX, refY, spec.StateAnchor, false)
			_ = sess.SleepInterruptible(time.Duration(settleMs) * time.Millisecond)
			break
		}
	}
	return turnedOn
}

func (sg *SettingsGuard) detectTab(eng *vision.Engine, img *image.RGBA, roi contract.Rect) int {
	for _, t := range sg.layout.Tabs {
		if _, _, ok := eng.MatchKeywords(img, roi, sg.layout.TabHeaderAnchor, t.Keywords); ok {
			return t.Index
		}
	}
	return -1
}

func (sg *SettingsGuard) doCapture(sess *platform.Session) (*image.RGBA, error) {
	if sg.captureFn != nil {
		return sg.captureFn()
	}
	if sess == nil {
		return nil, contract.NewFault(contract.ErrControllerFailed, "settings guard: nil session")
	}
	return sess.Capture()
}

func (sg *SettingsGuard) doTapKey(sess *platform.Session, bus *platform.InputBus, vk int) error {
	if sg.tapKeyFn != nil {
		return sg.tapKeyFn(vk)
	}
	if bus == nil {
		return nil
	}
	return bus.TapKey(sess, vk, 0)
}

func (sg *SettingsGuard) doClickRef(sess *platform.Session, bus *platform.InputBus, x, y int, anchor contract.AnchorMode, allowRedline bool) error {
	if sg.clickRefFn != nil {
		return sg.clickRefFn(x, y, anchor, allowRedline)
	}
	if bus == nil {
		return nil
	}
	return bus.ClickRef(sess, x, y, anchor, allowRedline)
}

func (sg *SettingsGuard) doSleep(sess *platform.Session, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if sg.sleepFn != nil {
		return sg.sleepFn(d)
	}
	if sess == nil {
		return nil
	}
	return sess.SleepInterruptible(d)
}

func (sg *SettingsGuard) doNow() time.Time {
	if sg.nowFn != nil {
		return sg.nowFn()
	}
	return time.Now()
}

func (sg *SettingsGuard) pollUntil(sess *platform.Session, timeout, step time.Duration, check func() bool) (bool, error) {
	if step <= 0 {
		step = 200 * time.Millisecond
	}
	deadline := sg.doNow().Add(max(timeout, step))
	for {
		rem := deadline.Sub(sg.doNow())
		if rem <= 0 {
			return false, nil
		}
		if err := sg.doSleep(sess, min(step, rem)); err != nil {
			return false, err
		}
		if check() {
			return true, nil
		}
		if sess != nil && sess.Stopping() {
			return false, contract.NewFault(contract.ErrCancelled, "settings guard stopped")
		}
	}
}

func (sg *SettingsGuard) openSettings(eng *vision.Engine, bus *platform.InputBus) error {
	if eng == nil {
		return contract.NewFault(contract.ErrConfigInvalid, "settings guard: nil vision engine")
	}
	sess := eng.Session()
	headerROI, escROI, tm := contract.RectFromArray(sg.layout.TabHeaderROI), contract.RectFromArray(sg.layout.EscMenuROI), sg.layout.Timings
	const pollStep = 200 * time.Millisecond

	matchTab := func(img *image.RGBA) bool {
		return img != nil && sg.detectTab(eng, img, headerROI) >= 0
	}
	matchEsc := func(img *image.RGBA) bool {
		if img == nil {
			return false
		}
		_, _, ok := eng.MatchKeywords(img, escROI, contract.AnchorCenter, sg.layout.EscMenuTerms)
		return ok
	}

	inEsc, sentEsc := false, false
	if img, err := sg.doCapture(sess); err == nil {
		if matchTab(img) {
			return nil
		}
		inEsc = matchEsc(img)
	}

	if !inEsc {
		if err := sg.doTapKey(sess, bus, sg.layout.VK.Esc); err != nil {
			return err
		}
		sentEsc = true
		escTimeout := time.Duration(max(tm.EscFadeMs+max(tm.OpenPollAttempts-1, 1)*tm.EscPollMs, 1500)) * time.Millisecond
		tabReady := false
		hit, err := sg.pollUntil(sess, escTimeout, pollStep, func() bool {
			img, cErr := sg.doCapture(sess)
			if cErr != nil {
				return false
			}
			if matchTab(img) {
				tabReady = true
				return true
			}
			return matchEsc(img)
		})
		if err != nil {
			return err
		}
		if tabReady {
			return nil
		}
		inEsc = hit
	}
	if !inEsc {
		return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: ESC menu not visible")
	}
	if sentEsc {
		// Short interactability settle once ESC menu text is already rendered on screen.
		settleMs := min(max(tm.EscReadySettleMs, 0), 200)
		if err := sg.doSleep(sess, time.Duration(settleMs)*time.Millisecond); err != nil {
			return err
		}
	}

	gearAttempts := max(tm.GearClickAttempts, 1)
	gearTimeout := time.Duration(max(tm.GearOpenMs+2*tm.GearPollMs, 1500)) * time.Millisecond
	for attempt := range gearAttempts {
		if err := sg.doClickRef(sess, bus, sg.layout.EscSettingsGearXY[0], sg.layout.EscSettingsGearXY[1], sg.layout.EscSettingsGearAnchor, false); err != nil {
			return err
		}
		hit, err := sg.pollUntil(sess, gearTimeout, pollStep, func() bool {
			img, cErr := sg.doCapture(sess)
			return cErr == nil && matchTab(img)
		})
		if err != nil {
			return err
		}
		if hit {
			return nil
		}
		if attempt >= gearAttempts-1 {
			break
		}
		if img, cErr := sg.doCapture(sess); cErr != nil || !matchEsc(img) {
			break
		}
	}
	if img, cErr := sg.doCapture(sess); cErr == nil && matchEsc(img) {
		_ = sg.doTapKey(sess, bus, sg.layout.VK.Esc)
		_ = sg.doSleep(sess, time.Duration(min(max(tm.ExitSettleMs, 200), 400))*time.Millisecond)
	}
	return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: settings tab header not visible")
}

func (sg *SettingsGuard) navigateToTab(eng *vision.Engine, bus *platform.InputBus, targetIdx int, poll time.Duration) error {
	sess := eng.Session()
	ring, headerROI, misses := max(len(sg.layout.Tabs), sess.Config().Navigation.SettingsTabRingSize), contract.RectFromArray(sg.layout.TabHeaderROI), 0
	for range ring + 1 {
		img, err := sess.Capture()
		if err != nil {
			return err
		}
		curIdx := sg.detectTab(eng, img, headerROI)
		if curIdx == targetIdx {
			return nil
		}
		if curIdx < 0 {
			misses++
			if misses >= 2 {
				return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: lost tab header")
			}
		} else {
			misses = 0
		}
		vk := sg.layout.VK.Next
		if curIdx >= 0 && (curIdx-targetIdx+ring)%ring < (targetIdx-curIdx+ring)%ring {
			vk = sg.layout.VK.Prev
		}
		if err := bus.TapKey(sess, vk, 0); err != nil {
			return err
		}
		if err := sess.SleepInterruptible(max(poll, time.Duration(sg.layout.Timings.TabStepMs)*time.Millisecond)); err != nil {
			return err
		}
	}
	return contract.NewFault(contract.ErrNavigationTimeout, "failed to reach target settings tab")
}
