package bounties

import (
	"encoding/json"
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

// RuntimeTracker 在单次悬赏任务周期内跟踪已接取/点击的小悬赏与大悬赏数量，确保 scope 与限额严格生效。
type RuntimeTracker struct {
	mu              sync.Mutex
	smallSelections int
	bigSelections   int
	triedSmallIdx   map[int]bool
	pending         bountySelection
}

func NewRuntimeTracker() *RuntimeTracker {
	return &RuntimeTracker{triedSmallIdx: map[int]bool{}}
}

func (rt *RuntimeTracker) Reset() {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.pending = bountySelection{}
	rt.smallSelections = 0
	rt.bigSelections = 0
	rt.triedSmallIdx = map[int]bool{}
}

func (rt *RuntimeTracker) counts() (small, big int, tried map[int]bool) {
	if rt == nil {
		return 0, 0, nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	cp := make(map[int]bool, len(rt.triedSmallIdx))
	for k, v := range rt.triedSmallIdx {
		cp[k] = v
	}
	return rt.smallSelections, rt.bigSelections, cp
}

func (rt *RuntimeTracker) recordSelection(kind string, smallIdx int) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if kind == "small" {
		rt.smallSelections++
		if smallIdx >= 0 {
			rt.triedSmallIdx[smallIdx] = true
		}
		return
	}
	if kind == "big" {
		rt.bigSelections++
	}
}

// DecodeRunParams 先读取 RunBounties_Run.attach 配置，再叠加叶子节点自定义参数。
func DecodeRunParams(sess *platform.Session, paramJSON string) RunParams {
	p := DefaultParams()
	if sess != nil {
		if rawNode, err := sess.GetNodeJSON("RunBounties_Run"); err == nil && rawNode != "" {
			var wrapper struct {
				Attach json.RawMessage `json:"attach"`
			}
			if json.Unmarshal([]byte(rawNode), &wrapper) == nil && len(wrapper.Attach) > 0 {
				_ = json.Unmarshal(wrapper.Attach, &p)
			}
		}
	}
	if paramJSON != "" {
		_ = json.Unmarshal([]byte(paramJSON), &p)
	}
	return p
}

// InitAction 实现 RunBounties_Init CustomAction：重置悬赏会话计数并记录当前 Bounty_Scope 与限额策略。
type InitAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	tracker *RuntimeTracker
}

func NewInitAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, tracker *RuntimeTracker) *InitAction {
	return &InitAction{cfg: cfg, paths: paths, diag: diag, tracker: tracker}
}

var _ maa.CustomActionRunner = (*InitAction)(nil)

func (a *InitAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	paramJSON := ""
	if arg != nil {
		paramJSON = arg.CustomActionParam
	}
	p := DecodeRunParams(sess, paramJSON)
	a.tracker.Reset()
	a.diag.Emit("bounties", "session_init", map[string]any{
		"scope":         p.Scope,
		"max_bounties":  p.MaxBounties,
		"max_small":     p.MaxSmall,
		"main_dps_slot": p.MainDPSSlot,
		"dry_run":       p.DryRun,
	})
	return true
}

type detailNodeCandidate struct {
	Index     int
	Pos       [2]int
	HasMarker bool
	Completed bool
}

func hasSubNodePortrait(img *image.RGBA, center [2]int) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	x0 := max(center[0]-42, 0)
	y0 := max(center[1]-42, 0)
	x1 := min(center[0]+42, b.Dx())
	y1 := min(center[1]+42, b.Dy())
	whitePx := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 200 && c.G > 200 && c.B > 200 {
				whitePx++
			}
		}
	}
	return whitePx >= 80
}

func chooseDetailTarget(p RunParams, lay Layout, cands []detailNodeCandidate, smallUsed, bigUsed int, triedSmall map[int]bool) (kind string, idx int, pt [2]int, ok bool) {
	maxSmall := max(p.MaxSmall, 1)
	maxBig := max(p.MaxBounties, 1)
	if smallUsed < maxSmall {
		for _, c := range cands {
			if c.HasMarker && !c.Completed && !triedSmall[c.Index] {
				return "small", c.Index, c.Pos, true
			}
		}
	}
	if IsSmallOnlyScope(p) {
		return "", -1, [2]int{}, false
	}
	if bigUsed < maxBig {
		bigXY, hasBig := lay.ClickPoints["big_bounty_node"]
		if !hasBig || bigXY[0] <= 0 {
			bigXY = [2]int{640, 320}
		}
		return "big", -1, bigXY, true
	}
	return "", -1, [2]int{}, false
}

// SelectNodeRecognition 实现 RunBounties_SelectNode CustomRecognition：
// 在悬赏详情页按 RunBounties_Run.attach.scope（"all" / "small_only"）与限额挑选可点击节点。
type SelectNodeRecognition struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	tracker *RuntimeTracker
}

func NewSelectNodeRecognition(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, tracker *RuntimeTracker) *SelectNodeRecognition {
	return &SelectNodeRecognition{cfg: cfg, paths: paths, diag: diag, tracker: tracker}
}

var _ maa.CustomRecognitionRunner = (*SelectNodeRecognition)(nil)

type detailEvalOutcome struct {
	Hit          bool
	Complete     bool
	OnDetailPage bool
	Kind         string
	Index        int
	Pos          [2]int
}

func isQuotaComplete(p RunParams, smallUsed, bigUsed int) bool {
	if IsSmallOnlyScope(p) {
		return smallUsed >= max(p.MaxSmall, 1)
	}
	return bigUsed >= max(p.MaxBounties, 1)
}

// findNextSmallCandidate 按槽位顺序懒扫描未尝试且有头像标记的小悬赏节点，
// 仅在必要时触发单个节点 ROI 的已完成 OCR，命中首个可选节点即刻停止。
func findNextSmallCandidate(eng *vision.Engine, img *image.RGBA, lay Layout, tried map[int]bool) (int, [2]int, bool) {
	for i, pos := range lay.SubNodePositions {
		if tried[i] || !hasSubNodePortrait(img, pos) {
			continue
		}
		compROI := [4]int{pos[0] - 70, pos[1] - 55, 140, 110}
		if matchKW(eng, img, compROI, lay.OCRKeywords["node_complete"]) {
			continue
		}
		return i, pos, true
	}
	return -1, [2]int{}, false
}

func evaluateDetailNode(
	eng *vision.Engine,
	img *image.RGBA,
	lay Layout,
	p RunParams,
	completeMode bool,
	smallUsed, bigUsed int,
	tried map[int]bool,
) detailEvalOutcome {
	if completeMode && !IsSmallOnlyScope(p) && !isQuotaComplete(p, smallUsed, bigUsed) {
		return detailEvalOutcome{}
	}
	if !matchKWAt(eng, img, lay.ROIs["detail_header"], contract.AnchorLeft, lay.OCRKeywords["detail_page"]) {
		return detailEvalOutcome{}
	}
	if matchKW(eng, img, lay.ROIs["target_panel_action"], lay.OCRKeywords["panel_track"]) {
		return detailEvalOutcome{}
	}

	if completeMode {
		if isQuotaComplete(p, smallUsed, bigUsed) {
			return detailEvalOutcome{Hit: true, Complete: true, OnDetailPage: true}
		}
		// small_only 且小悬赏计数未达 MaxSmall：仅扫描板上是否还有未完成且未尝试的小悬赏；若全部完成则完结退出。
		if _, _, hasMore := findNextSmallCandidate(eng, img, lay, tried); !hasMore {
			return detailEvalOutcome{Hit: true, Complete: true, OnDetailPage: true}
		}
		return detailEvalOutcome{OnDetailPage: true}
	}

	var cands []detailNodeCandidate
	if smallUsed < max(p.MaxSmall, 1) {
		if idx, pos, ok := findNextSmallCandidate(eng, img, lay, tried); ok {
			cands = []detailNodeCandidate{{Index: idx, Pos: pos, HasMarker: true, Completed: false}}
		}
	}
	kind, idx, pt, ok := chooseDetailTarget(p, lay, cands, smallUsed, bigUsed, tried)
	if !ok {
		return detailEvalOutcome{OnDetailPage: true}
	}
	return detailEvalOutcome{Hit: true, OnDetailPage: true, Kind: kind, Index: idx, Pos: pt}
}

func (r *SelectNodeRecognition) Run(ctx *maa.Context, arg *maa.CustomRecognitionArg) (*maa.CustomRecognitionResult, bool) {
	sess, err := platform.NewSession(ctx, r.cfg, r.paths, r.diag)
	if err != nil {
		return nil, false
	}
	paramJSON := ""
	if arg != nil {
		paramJSON = arg.CustomRecognitionParam
	}
	var mode struct {
		Complete bool `json:"complete"`
	}
	_ = json.Unmarshal([]byte(paramJSON), &mode)
	p := DecodeRunParams(sess, paramJSON)
	if p.DryRun {
		return nil, false
	}
	smallUsed, bigUsed, tried := r.tracker.counts()
	if mode.Complete && !IsSmallOnlyScope(p) && !isQuotaComplete(p, smallUsed, bigUsed) {
		return nil, false
	}
	lay, err := LoadLayout(r.paths.DataPath())
	if err != nil {
		return nil, false
	}
	var img *image.RGBA
	if arg != nil && arg.Img != nil {
		img = vision.ToRGBA(arg.Img)
	} else {
		img, err = sess.Capture()
	}
	if err != nil || img == nil {
		return nil, false
	}
	eng := vision.NewEngine(sess, sess.Paths().ActiveLocale())
	out := evaluateDetailNode(eng, img, lay, p, mode.Complete, smallUsed, bigUsed, tried)
	if !out.Hit {
		if !mode.Complete && out.OnDetailPage {
			r.diag.Emit("bounties", "detail_scope_done", map[string]any{
				"scope":      p.Scope,
				"small_used": smallUsed,
				"big_used":   bigUsed,
			})
		}
		return nil, false
	}
	if out.Complete {
		return &maa.CustomRecognitionResult{Box: maa.Rect{20, 15, 220, 60}}, true
	}
	detail, err := json.Marshal(bountySelection{
		Kind:  out.Kind,
		Index: out.Index,
		Scope: p.Scope,
	})
	if err != nil {
		return nil, false
	}
	r.diag.Emit("bounties", "detail_node_selected", map[string]any{
		"kind":  out.Kind,
		"index": out.Index,
		"scope": p.Scope,
		"x":     out.Pos[0],
		"y":     out.Pos[1],
	})
	return &maa.CustomRecognitionResult{
		Box:    maa.Rect{out.Pos[0] - 15, out.Pos[1] - 15, 30, 30},
		Detail: string(detail),
	}, true
}

// WalkToBoardAction 实现 RunBounties_WalkToBoard CustomAction 原子动作：
// 在大世界向「万事公契栏」前进步行并按 F 打开公契板（待补齐大世界公契栏交互实机截图）。
type WalkToBoardAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream
	bus   *platform.InputBus
}

func NewWalkToBoardAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *WalkToBoardAction {
	return &WalkToBoardAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*WalkToBoardAction)(nil)

func (a *WalkToBoardAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	paramJSON := ""
	if arg != nil {
		paramJSON = arg.CustomActionParam
	}
	p := DecodeRunParams(sess, paramJSON)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	act := c3.NewActuators(a.bus, sess.Config().C3, c3.ResolveLayout(sess))

	for step := range 8 {
		if sess.Stopping() {
			return false
		}
		img, cErr := sess.Capture()
		if cErr != nil {
			return false
		}
		if matchKWAt(eng, img, lay.ROIs["detail_header"], contract.AnchorLeft, lay.OCRKeywords["poster_wall"]) ||
			matchKW(eng, img, lay.ROIs["board_action"], lay.OCRKeywords["board_accept"]) ||
			matchKW(eng, img, lay.ROIs["board_action"], lay.OCRKeywords["board_view"]) {
			a.diag.Emit("bounties", "walk_to_board_opened", map[string]any{"step": step})
			return true
		}
		if matchKW(eng, img, lay.ROIs["interact_prompt"], lay.OCRKeywords["poster_wall"]) ||
			matchKW(eng, img, lay.ROIs["interact_prompt"], lay.OCRKeywords["board_view"]) ||
			matchKW(eng, img, lay.ROIs["interact_prompt"], lay.OCRKeywords["interact_talk"]) {
			_ = act.TapInteract(sess)
			_ = sess.SleepInterruptible(1200 * time.Millisecond)
			a.diag.Emit("bounties", "walk_to_board_interact", map[string]any{"step": step})
			return true
		}
		if !matchKWAt(eng, img, lay.ROIs["world_hud"], contract.AnchorRight, lay.OCRKeywords["world_idle"]) {
			return false
		}
		_ = act.StepMove(sess, c3.MoveForward, 500)
		_ = sess.SleepInterruptible(260 * time.Millisecond)
	}
	return false
}

// WorldHomingAndEngageAction 实现 RunBounties_NavigateAndFight CustomAction 原子动作：
// 执行大世界 3C 目标趋近、主动开怪与有界战斗内核（CombatKernel）。
type WorldHomingAndEngageAction struct {
	cfg             config.Snapshot
	paths           platform.Paths
	diag            *platform.DiagStream
	bus             *platform.InputBus
	sgMu            sync.Mutex
	sgVerifiedUntil time.Time
}

func NewWorldHomingAndEngageAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *WorldHomingAndEngageAction {
	return &WorldHomingAndEngageAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*WorldHomingAndEngageAction)(nil)

func (a *WorldHomingAndEngageAction) isSettingsGuardRecentlyVerified(now time.Time) bool {
	a.sgMu.Lock()
	defer a.sgMu.Unlock()
	return now.Before(a.sgVerifiedUntil)
}

func (a *WorldHomingAndEngageAction) markSettingsGuardVerified(now time.Time) {
	a.sgMu.Lock()
	defer a.sgMu.Unlock()
	a.sgVerifiedUntil = now.Add(5 * time.Minute)
}

func (a *WorldHomingAndEngageAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	paramJSON := ""
	if arg != nil {
		paramJSON = arg.CustomActionParam
	}
	p := DecodeRunParams(sess, paramJSON)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	img, err := sess.Capture()
	if err != nil {
		return false
	}
	var sg *ariadne.SettingsGuard
	var snap ariadne.SettingsSnapshot
	sgApplied := false
	if p.UseSettingsGuard && !a.isSettingsGuardRecentlyVerified(time.Now()) &&
		matchKWAt(eng, img, lay.ROIs["world_hud"], contract.AnchorRight, lay.OCRKeywords["world_idle"]) {
		sg, _ = ariadne.NewSettingsGuard()
		if sg != nil {
			snap, _ = sg.Apply(eng, a.bus, true, true)
			sgApplied = true
			if snap.Captured && !snap.MinimapChanged && !snap.CombatChanged && len(snap.AssistsWereOff) == 0 {
				a.markSettingsGuardVerified(time.Now())
			}
			// SettingsGuard 打开并关闭了设置页，重新抓帧以获取当前最新画面。
			if fresh, cErr := sess.Capture(); cErr == nil {
				img = fresh
			} else {
				return false
			}
		}
	}
	defer func() {
		if sgApplied && p.RestoreSettingsOnExit && sg != nil {
			sg.Restore(eng, a.bus, snap, true, true)
		}
	}()

	c3Lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, sess.Config().C3, c3Lay)
	servo := c3.NewCameraServo(act, c3.NewCompassSensor(c3Lay), sess.Config().C3.Camera, sess.Paths().UserDataDir)
	radar := c3.NewRadarSensor(c3Lay)
	homing := c3.NewWorldMarkerHomingSkill(eng, act, servo, sess.Config().C3)
	engage := c3.NewEngageCombatSkill(eng, act, servo, radar, sess.Config().C3)
	kernel := c3.NewCombatKernel(act, c3.NewQTESensor(eng, c3Lay), radar, servo, sess.Config().C3.Combat)
	avatarMatcher, _ := vision.LoadAvatarMatcher(filepath.Join(a.paths.ResourceRoot(), "base", "image", "avatars"))
	ultRolesByID := c3.LoadCharacterUltRoles(a.paths.DataPath())

	var squadRoles []c3.SquadSlotRole
	mainDPSCharID := ""

	if matchKWAt(eng, img, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.OCRKeywords["combat_active"]) {
		return runBountyCombat(sess, eng, kernel, avatarMatcher, ultRolesByID, c3Lay, lay, img, p, &squadRoles, &mainDPSCharID)
	}

	interacted, _ := homing.Run(sess, c3.HomingOptions{
		MarkerTemplateRel: lay.MarkerTemplate,
		InteractROI:       contract.RectFromArray(lay.ROIs["interact_prompt"]),
		InteractAnchor:    contract.AnchorCenter,
		InteractTerms:     map[string][]string{"zh_cn": lay.OCRKeywords["interact_talk"], "en_us": lay.OCRKeywords["interact_talk"]},
		FloatingROI:       contract.Rect{},
		MaxSteps:          16,
		SearchYawOnMiss:   true,
		EngageAttackClose: true,
		AllowMount:        true,
	})
	var postImg *image.RGBA
	if !interacted {
		if afterImg, cErr := sess.Capture(); cErr == nil {
			postImg = afterImg
			if !matchKWAt(eng, afterImg, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.OCRKeywords["combat_active"]) &&
				!matchKW(eng, afterImg, lay.ROIs["dialogue_controls"], lay.OCRKeywords["dialogue_controls"]) {
				res := engage.Engage(sess, c3.EngageOptions{
					ArenaMinimap:      false,
					OpeningStrikes:    2,
					CombatCheckROI:    contract.RectFromArray(lay.ROIs["combat_objective"]),
					CombatCheckAnchor: contract.AnchorLeft,
					CombatTerms:       map[string][]string{"zh_cn": lay.OCRKeywords["combat_active"], "en_us": lay.OCRKeywords["combat_active"]},
				})
				a.diag.Emit("bounties", "world_engage_result", map[string]any{"aggro": res.AggroVerified})
				postImg = nil
			}
		}
	}
	if postImg == nil {
		if fresh, cErr := sess.Capture(); cErr == nil {
			postImg = fresh
		}
	}
	if postImg != nil &&
		matchKWAt(eng, postImg, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.OCRKeywords["combat_active"]) {
		return runBountyCombat(sess, eng, kernel, avatarMatcher, ultRolesByID, c3Lay, lay, postImg, p, &squadRoles, &mainDPSCharID)
	}
	a.diag.Emit("bounties", "world_homing_finished", map[string]any{"interacted": interacted})
	return interacted
}

// ClueObserveAction 实现 RunBounties_ObserveClues CustomAction 原子动作：
// 基于模板匹配定位线索观察准星，未命中时前后微调站位推进观察进度（待补齐线索观察实机截图）。
type ClueObserveAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream
	bus   *platform.InputBus
}

func NewClueObserveAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *ClueObserveAction {
	return &ClueObserveAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*ClueObserveAction)(nil)

func (a *ClueObserveAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	paramJSON := ""
	if arg != nil {
		paramJSON = arg.CustomActionParam
	}
	p := DecodeRunParams(sess, paramJSON)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	act := c3.NewActuators(a.bus, sess.Config().C3, c3.ResolveLayout(sess))
	clueTpl, _ := eng.LoadTemplate(clueEyeTemplateRel, 0)

	for step := range 10 {
		if sess.Stopping() {
			return false
		}
		img, cErr := sess.Capture()
		if cErr != nil {
			return false
		}
		if matchKW(eng, img, lay.ROIs["clue_finish_btn"], lay.OCRKeywords["clue_complete"]) ||
			matchKW(eng, img, lay.ROIs["clue_hud"], lay.OCRKeywords["clue_complete"]) {
			finXY := lay.ClickPoints["clue_finish"]
			_ = a.bus.ClickRef(sess, finXY[0], finXY[1], contract.AnchorRight, false)
			a.diag.Emit("bounties", "clue_completed", map[string]any{"steps": step})
			return true
		}
		if !matchKW(eng, img, lay.ROIs["clue_hud"], lay.OCRKeywords["clue_observe"]) {
			return true
		}
		if pt, score, hit := FindClueReticle(img, clueTpl); hit {
			_ = sess.ClickActual(pt.X, pt.Y, false)
			_ = sess.SleepInterruptible(250 * time.Millisecond)
			_ = sess.ClickActual(pt.X, pt.Y, false)
			a.diag.Emit("bounties", "clue_reticle_clicked", map[string]any{"x": pt.X, "y": pt.Y, "score": score})
			_ = sess.SleepInterruptible(300 * time.Millisecond)
			continue
		}
		dir := c3.MoveForward
		if step%5 < 2 {
			dir = c3.MoveBackward
		}
		_ = act.StepMove(sess, dir, 620)
		_ = sess.SleepInterruptible(250 * time.Millisecond)
	}
	return true
}

func matchKW(eng *vision.Engine, img *image.RGBA, roi [4]int, kws []string) bool {
	return matchKWAt(eng, img, roi, contract.AnchorCenter, kws)
}

func matchKWAt(eng *vision.Engine, img *image.RGBA, roi [4]int, anchor contract.AnchorMode, kws []string) bool {
	if len(kws) == 0 {
		return false
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), anchor, false)
	if err != nil {
		return false
	}
	_, hit := vision.ContainsAnyNormalized(txt, kws)
	return hit
}

func bountyCheckTerminal(eng *vision.Engine, f *image.RGBA, lay Layout) (c3.CombatOutcome, bool) {
	if f == nil || eng == nil {
		return "", false
	}
	if matchKW(eng, f, lay.ROIs["banner"], lay.OCRKeywords["defeat_banner"]) {
		return c3.CombatDefeat, true
	}
	if matchKW(eng, f, lay.ROIs["banner"], lay.OCRKeywords["victory_banner"]) ||
		matchKW(eng, f, lay.ROIs["banner"], lay.OCRKeywords["challenge_success"]) ||
		matchKW(eng, f, lay.ROIs["banner"], lay.OCRKeywords["bounty_complete"]) ||
		matchKW(eng, f, lay.ROIs["settlement_actions"], lay.OCRKeywords["bounty_complete"]) {
		return c3.CombatVictory, true
	}
	if matchKWAt(eng, f, lay.ROIs["world_hud"], contract.AnchorRight, lay.OCRKeywords["world_idle"]) &&
		!matchKWAt(eng, f, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.OCRKeywords["combat_active"]) {
		return c3.CombatVictory, true
	}
	return "", false
}

func runBountyCombat(
	sess *platform.Session,
	eng *vision.Engine,
	kernel *c3.CombatKernel,
	avatarMatcher *vision.AvatarMatcher,
	ultRolesByID map[string]c3.SquadSlotRole,
	c3Lay c3.Layout,
	lay Layout,
	img *image.RGBA,
	p RunParams,
	squadRoles *[]c3.SquadSlotRole,
	mainDPSCharID *string,
) bool {
	mainSlot := p.MainDPSSlot
	if len(*squadRoles) == 0 && avatarMatcher != nil {
		matches := c3.ScanSquadWheel(img, avatarMatcher, c3Lay)
		*squadRoles = c3.RolesFromWheelMatches(matches, ultRolesByID)
		if mainSlot < 1 || mainSlot > 4 {
			mainSlot = 1
		}
		if matches[mainSlot-1].Hit {
			*mainDPSCharID = matches[mainSlot-1].CharID
		}
	}
	if mainSlot < 1 || mainSlot > 4 {
		mainSlot = 1
	}
	cue := c3.StartLiveSilverCueSensor(sess)
	if cue != nil {
		defer cue.Close()
	}
	outcome, err := kernel.Run(sess, c3.CombatKernelConfig{
		SilverCue:       cue,
		Timeout:         time.Duration(max(p.CombatTimeoutS, 20.0) * float64(time.Second)),
		Mode:            c3.CombatModeSimplifiedAssist,
		ArenaMinimap:    false,
		MainDPSSlot:     mainSlot,
		MainDPSCharID:   *mainDPSCharID,
		SquadRoles:      *squadRoles,
		AvatarMatcher:   avatarMatcher,
		AttackHoldMs:    p.AttackHoldMs,
		IncludeSkill:    true,
		IncludeUltimate: true,
		CheckTerminal: func(f *image.RGBA, _ int) (c3.CombatOutcome, bool) {
			return bountyCheckTerminal(eng, f, lay)
		},
	})
	return err == nil && outcome == c3.CombatVictory
}

type bountySelection struct {
	Kind  string `json:"kind"`
	Index int    `json:"index"`
	Scope string `json:"scope"`
}

// BountyNodeAction 负责记录已点击候选，并在出现独立结算证据后更新配额。
type BountyNodeAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	tracker *RuntimeTracker
}

var _ maa.CustomActionRunner = (*BountyNodeAction)(nil)

func NewBountyNodeAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, tracker *RuntimeTracker) *BountyNodeAction {
	return &BountyNodeAction{cfg, paths, diag, tracker}
}

func (a *BountyNodeAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	if arg == nil {
		return false
	}
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	var params struct {
		Kind   string `json:"kind"`
		Target []int  `json:"target"`
	}
	_ = json.Unmarshal([]byte(arg.CustomActionParam), &params)
	if params.Kind != "" {
		if len(params.Target) != 2 {
			return false
		}
		if sess.ClickRef(params.Target[0], params.Target[1], contract.AnchorCenter, false) != nil {
			return false
		}
		a.tracker.mu.Lock()
		selected := a.tracker.pending
		if selected.Kind == params.Kind {
			a.tracker.pending = bountySelection{}
		}
		a.tracker.mu.Unlock()
		if selected.Kind == params.Kind {
			a.tracker.recordSelection(selected.Kind, selected.Index)
		}
		return true
	}
	d := arg.RecognitionDetail
	if d == nil || d.Results == nil || d.Results.Best == nil {
		return false
	}
	out, ok := d.Results.Best.AsCustom()
	var selection bountySelection
	if !ok || json.Unmarshal([]byte(out.Detail), &selection) != nil {
		return false
	}
	if sess.ClickActual(arg.Box[0]+arg.Box[2]/2, arg.Box[1]+arg.Box[3]/2, false) != nil {
		return false
	}
	a.tracker.mu.Lock()
	a.tracker.pending = selection
	a.tracker.mu.Unlock()
	return true
}
