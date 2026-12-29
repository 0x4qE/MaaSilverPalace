package hilbert

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"sync"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// RuntimeTracker 在单次希尔伯特旅馆任务周期内统一维护目标房间配额、已通关房间计数与室内寻路状态，
// 避免通过 CombatNode.max_hit 截断战斗、漏计非战斗房（商店/事件/支援），或同一房间战后选卡重复计数。
type RuntimeTracker struct {
	mu               sync.Mutex
	maxRooms         int
	roomsCleared     int
	lastRoomNum      int
	curRoomCleared   bool
	sawActiveRoomObj bool
	activeRoomType   string
	nav              NavState
}

func NewRuntimeTracker() *RuntimeTracker {
	return &RuntimeTracker{maxRooms: DefaultParams().MaxRooms}
}

func (rt *RuntimeTracker) Reset(maxRooms int) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.maxRooms = maxRooms
	rt.roomsCleared = 0
	rt.lastRoomNum = 0
	rt.curRoomCleared = false
	rt.sawActiveRoomObj = false
	rt.activeRoomType = ""
	rt.nav.Reset()
}

func (rt *RuntimeTracker) RecordRoomCleared(roomType string) (cleared, maxRooms int) {
	if rt == nil {
		return 0, 0
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	_ = roomType
	rt.roomsCleared++
	rt.curRoomCleared = true
	rt.sawActiveRoomObj = false
	rt.activeRoomType = ""
	rt.nav.Reset()
	return rt.roomsCleared, rt.maxRooms
}

// RecordCurrentRoomClearedOnce 在当前房间内幂等地计入 1 间已通关配额，
// 避免战斗胜利后再触发战后选卡/二次进店时重复累加，同时保证非战斗房（商店/选卡/事件）准确计入。
func (rt *RuntimeTracker) RecordCurrentRoomClearedOnce(roomType string) (cleared, maxRooms int, counted bool) {
	if rt == nil {
		return 0, 0, false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	_ = roomType
	rt.nav.Reset()
	if rt.curRoomCleared {
		return rt.roomsCleared, rt.maxRooms, false
	}
	rt.roomsCleared++
	rt.curRoomCleared = true
	rt.sawActiveRoomObj = false
	rt.activeRoomType = ""
	return rt.roomsCleared, rt.maxRooms, true
}

// MarkRoomActivity 记录当前房间观察到未完成的房间内目标（战斗/事件/商店/退房），
// 供无战斗且无弹窗的事件房在转为「选择一扇门」时精确结算当前房间配额。
func (rt *RuntimeTracker) MarkRoomActivity(roomType string) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.curRoomCleared {
		rt.sawActiveRoomObj = true
		rt.activeRoomType = roomType
	}
}

// CommitPendingRoomOnTransition 在当前房间已出现过活动目标且转入「选择一扇门」过渡态时提交 1 间计数。
func (rt *RuntimeTracker) CommitPendingRoomOnTransition() (committed bool, cleared, maxRooms int) {
	if rt == nil {
		return false, 0, 0
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.sawActiveRoomObj && !rt.curRoomCleared {
		rt.roomsCleared++
		rt.curRoomCleared = true
		rt.sawActiveRoomObj = false
		rt.activeRoomType = ""
		return true, rt.roomsCleared, rt.maxRooms
	}
	return false, rt.roomsCleared, rt.maxRooms
}

// HasPendingQuotaCompletion 判断若提交当前尚未计数的活跃房间是否即可达到 max_rooms 上限。
func (rt *RuntimeTracker) HasPendingQuotaCompletion() bool {
	if rt == nil {
		return false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.maxRooms > 0 && rt.sawActiveRoomObj && !rt.curRoomCleared && rt.roomsCleared+1 >= rt.maxRooms
}

func (rt *RuntimeTracker) RecordCombatVictory() (cleared, maxRooms int) {
	cleared, maxRooms, _ = rt.RecordCurrentRoomClearedOnce("combat")
	return cleared, maxRooms
}

func (rt *RuntimeTracker) QuotaReached() (reached bool, cleared, maxRooms int) {
	if rt == nil {
		return false, 0, 0
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.maxRooms > 0 && rt.roomsCleared >= rt.maxRooms, rt.roomsCleared, rt.maxRooms
}

func (rt *RuntimeTracker) SyncRoomNumber(cur int) bool {
	if rt == nil || cur <= 0 {
		return false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if cur != rt.lastRoomNum {
		if rt.lastRoomNum > 0 && cur > rt.lastRoomNum && rt.sawActiveRoomObj && !rt.curRoomCleared {
			rt.roomsCleared++
		}
		rt.lastRoomNum = cur
		rt.curRoomCleared = false
		rt.sawActiveRoomObj = false
		rt.activeRoomType = ""
		rt.nav.Reset()
		return true
	}
	return false
}

func (rt *RuntimeTracker) ResetNav() {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.nav.Reset()
}

func (rt *RuntimeTracker) WithNav(fn func(*NavState) bool) bool {
	if rt == nil {
		var tmp NavState
		return fn(&tmp)
	}
	rt.mu.Lock()
	nav := rt.nav
	rt.mu.Unlock()
	ok := fn(&nav)
	rt.mu.Lock()
	rt.nav = nav
	rt.mu.Unlock()
	return ok
}

// InitAction 实现 RunHilbert_Init CustomAction：重置旅馆房间计数与室内寻路游标，记录目标房间数。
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
	p := decodeRunAttach(sess, arg)
	a.tracker.Reset(p.MaxRooms)
	a.diag.Emit("hilbert", "session_init", map[string]any{
		"tier":       p.Tier,
		"difficulty": p.Difficulty,
		"max_rooms":  p.MaxRooms,
		"dry_run":    p.DryRun,
	})
	return true
}

// CheckQuotaRecognition 实现 RunHilbert_CheckQuota CustomRecognition：
// 当已通关房间数达到 max_rooms 且当前处于安全脱战室内态（选卡已领完、非战斗中）时命中，触发按 ESC 保留进度离店。
type CheckQuotaRecognition struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	tracker *RuntimeTracker
}

func NewCheckQuotaRecognition(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, tracker *RuntimeTracker) *CheckQuotaRecognition {
	return &CheckQuotaRecognition{cfg: cfg, paths: paths, diag: diag, tracker: tracker}
}

var _ maa.CustomRecognitionRunner = (*CheckQuotaRecognition)(nil)

func (r *CheckQuotaRecognition) Run(ctx *maa.Context, arg *maa.CustomRecognitionArg) (*maa.CustomRecognitionResult, bool) {
	reached, cleared, maxRooms := r.tracker.QuotaReached()
	pendingComplete := !reached && r.tracker.HasPendingQuotaCompletion()
	if !reached && !pendingComplete {
		return nil, false
	}
	sess, err := platform.NewSession(ctx, r.cfg, r.paths, r.diag)
	if err != nil {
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
	eng := vision.NewEngine(sess, r.paths.ActiveLocale())
	if matchKWAt(eng, img, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.Keywords("combat_active")) {
		return nil, false
	}
	inTransition := matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_transition"))
	if pendingComplete {
		if !inTransition {
			return nil, false
		}
		r.tracker.CommitPendingRoomOnTransition()
		reached, cleared, maxRooms = r.tracker.QuotaReached()
		if !reached {
			return nil, false
		}
	}
	inSafeRoom := inTransition ||
		matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_idle")) ||
		matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_event")) ||
		matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_shop"))
	if !inSafeRoom {
		return nil, false
	}
	r.diag.Emit("hilbert", "quota_reached_save_exit", map[string]any{
		"rooms_cleared": cleared,
		"max_rooms":     maxRooms,
	})
	return &maa.CustomRecognitionResult{
		Box: maa.Rect{20, 180, 260, 50},
	}, true
}

// Layout 定义希尔伯特旅馆所需 ROI、选卡坐标与多语系 OCR 关键词配置（对应 data/hilbert/layout.json）。
type Layout struct {
	ROIs              map[string][4]int              `json:"rois"`
	ClickPoints       map[string][2]int              `json:"click_points"`
	CardPositions     [][2]int                       `json:"card_positions"`
	CardBoxes         [][4]int                       `json:"card_boxes"`
	ShopCourtesySlots [][2]int                       `json:"shop_courtesy_slots"`
	ShopCatalystSlots [][2]int                       `json:"shop_catalyst_slots"`
	OCRKeywords       map[string]map[string][]string `json:"ocr_keywords"`
}

// Keywords 按确定顺序合并指定词条键的全部语系关键词。
func (l Layout) Keywords(key string) []string {
	return platform.MergeLocaleTerms(l.OCRKeywords[key])
}

// LoadLayout 从数据目录加载希尔伯特旅馆布局配置。
func LoadLayout(dataDir string) (Layout, error) {
	p := filepath.Join(dataDir, "hilbert", "layout.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "读取 hilbert/layout.json 失败", err)
	}
	var lay Layout
	if err := json.Unmarshal(raw, &lay); err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "解析 hilbert/layout.json 失败", err)
	}
	return lay, nil
}

// RunParams 定义希尔伯特旅馆原子动作的可配置参数（由 Pipeline attach 传入）。
type RunParams struct {
	Tier               int     `json:"tier"`
	Difficulty         int     `json:"difficulty"`
	MaxRooms           int     `json:"max_rooms"`
	MainDPSSlot        int     `json:"main_dps_slot"`
	PreferredCardIndex int     `json:"preferred_card_index"`
	RouteStrategy      string  `json:"route_strategy"` // "balanced" | "fast_safe" | "combat_max"
	UseCatalystRefresh bool    `json:"use_catalyst_refresh"`
	UseShop            bool    `json:"use_shop"`
	CombatTimeoutS     float64 `json:"combat_timeout_s"`
	DryRun             bool    `json:"dry_run"`
}

// DefaultParams 返回希尔伯特旅馆默认安全参数。
func DefaultParams() RunParams {
	return RunParams{
		Tier:               1,
		Difficulty:         1,
		MaxRooms:           8,
		MainDPSSlot:        0,
		PreferredCardIndex: 0,
		RouteStrategy:      "balanced",
		UseCatalystRefresh: true,
		UseShop:            true,
		CombatTimeoutS:     180.0,
	}
}

func decodeRunAttach(sess *platform.Session, arg *maa.CustomActionArg) RunParams {
	p := DefaultParams()
	if sess != nil {
		if rawNode, err := sess.GetNodeJSON("RunHilbert_Run"); err == nil && rawNode != "" {
			var wrapper struct {
				Attach json.RawMessage `json:"attach"`
			}
			if json.Unmarshal([]byte(rawNode), &wrapper) == nil && len(wrapper.Attach) > 0 {
				_ = json.Unmarshal(wrapper.Attach, &p)
			}
		}
		_ = sess.DecodeActionParams(arg, &p)
	}
	return p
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

// IsCardConfirmActive checks whether the card confirm button ROI is lit/enabled
// (mean luma >= 145) rather than disabled gray.
func IsCardConfirmActive(img *image.RGBA, lay Layout) bool {
	if img == nil {
		return false
	}
	xy, ok := lay.ClickPoints["card_confirm"]
	if !ok {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(xy[0]-36, b.Min.X), max(xy[1]-14, b.Min.Y)
	x1, y1 := min(xy[0]+36, b.Max.X), min(xy[1]+14, b.Max.Y)
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	var sumLuma, count int
	for y := y0; y < y1; y++ {
		off := (y - b.Min.Y) * img.Stride
		for x := x0; x < x1; x++ {
			p := off + (x-b.Min.X)*4
			luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			sumLuma += luma
			count++
		}
	}
	return count > 0 && sumLuma/count >= 145
}

func handleSmartCardPick(sess *platform.Session, bus *platform.InputBus, eng *vision.Engine, img *image.RGBA, lay Layout, p RunParams, carry CharacterSynergy, isCatalyst bool) bool {
	evals := EvaluateCards(eng, img, lay, carry, isCatalyst)
	best := BestCard(evals, p.PreferredCardIndex)
	if isCatalyst && p.UseCatalystRefresh {
		metaTxt, _ := eng.OCRText(img, contract.RectFromArray(lay.ROIs["refresh_meta"]), contract.AnchorRight, false)
		btnTxt, _ := eng.OCRText(img, contract.RectFromArray(lay.ROIs["refresh_btn"]), contract.AnchorRight, false)
		tkTxt, _ := eng.OCRText(img, contract.RectFromArray(lay.ROIs["modal_tickets"]), contract.AnchorRight, false)
		if cost, rem, ok := ParseRefreshInfo(metaTxt, btnTxt, lay.Keywords("refresh_btn")); ok && ShouldRefreshCatalyst(best, ParseTickets(tkTxt), cost, rem) {
			refXY := lay.ClickPoints["card_refresh"]
			_ = bus.ClickRef(sess, refXY[0], refXY[1], contract.AnchorRight, false)
			_ = sess.SleepInterruptible(900 * time.Millisecond)
			return false
		}
	}
	if len(lay.CardPositions) > 0 {
		idx := min(max(best.Index, 0), len(lay.CardPositions)-1)
		cardXY := lay.CardPositions[idx]
		_ = bus.ClickRef(sess, cardXY[0], cardXY[1], contract.AnchorCenter, false)
		_ = sess.SleepInterruptible(120 * time.Millisecond)
	}
	// Poll confirm button highlight state (gray -> lit) instead of blind fixed sleep & re-click.
	confirmActive := false
	for range 5 {
		if fresh, err := sess.Capture(); err == nil && IsCardConfirmActive(fresh, lay) {
			confirmActive = true
			break
		}
		_ = sess.SleepInterruptible(100 * time.Millisecond)
	}
	if confirmActive {
		confirmXY := lay.ClickPoints["card_confirm"]
		_ = bus.ClickRef(sess, confirmXY[0], confirmXY[1], contract.AnchorRight, false)
		_ = sess.SleepInterruptible(800 * time.Millisecond)
		return true
	}
	return false
}

func handleShopModal(sess *platform.Session, bus *platform.InputBus, eng *vision.Engine, lay Layout, carry CharacterSynergy) {
	buyXY := lay.ClickPoints["shop_buy"]
	// 购买全部经济实惠的礼宾卡（无槽位上限，直接提供被动增益）。
	for _, slot := range lay.ShopCourtesySlots {
		_ = bus.ClickRef(sess, slot[0], slot[1], contract.AnchorLeft, false)
		_ = sess.SleepInterruptible(350 * time.Millisecond)
		_ = bus.ClickRef(sess, buyXY[0], buyXY[1], contract.AnchorRight, false)
		_ = sess.SleepInterruptible(500 * time.Millisecond)
	}
	// 遍历催化剂货架，选购与主 C 属性或核心标签协同的高分催化剂。
	for _, slot := range lay.ShopCatalystSlots {
		_ = bus.ClickRef(sess, slot[0], slot[1], contract.AnchorLeft, false)
		_ = sess.SleepInterruptible(350 * time.Millisecond)
		curImg, err := sess.Capture()
		if err != nil {
			break
		}
		desc, _ := eng.OCRText(curImg, contract.RectFromArray(lay.ROIs["shop_desc"]), contract.AnchorRight, false)
		if scoreCardText(0, desc, "blue", carry, true).Score >= 32 {
			_ = bus.ClickRef(sess, buyXY[0], buyXY[1], contract.AnchorRight, false)
			_ = sess.SleepInterruptible(500 * time.Millisecond)
		}
	}
	_ = bus.TapKey(sess, platform.VKEscape, 0)
	_ = sess.SleepInterruptible(700 * time.Millisecond)
}

// RoomNavAction 实现 RunHilbert_NavigateRoom CustomAction 原子动作：
// 复用已冻结的 navigation.go 契约完成室内无小地图 3D 寻门、钩索、补给点与事件/退房桌趋近。
type RoomNavAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	bus     *platform.InputBus
	tracker *RuntimeTracker
}

func NewRoomNavAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus, tracker *RuntimeTracker) *RoomNavAction {
	return &RoomNavAction{cfg: cfg, paths: paths, diag: diag, bus: bus, tracker: tracker}
}

var _ maa.CustomActionRunner = (*RoomNavAction)(nil)

func (a *RoomNavAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	p := decodeRunAttach(sess, arg)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	img, err := sess.Capture()
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	if progTxt, pErr := eng.OCRText(img, contract.RectFromArray(lay.ROIs["room_progress"]), contract.AnchorLeft, false); pErr == nil {
		if cur, _, ok := ParseProgress(progTxt); ok {
			a.tracker.SyncRoomNumber(cur)
		}
	}
	c3Lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, sess.Config().C3, c3Lay)
	servo := c3.NewCameraServo(act, c3.NewCompassSensor(c3Lay), sess.Config().C3.Camera, sess.Paths().UserDataDir)

	return a.tracker.WithNav(func(nav *NavState) bool {
		switch {
		case matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_checkout")):
			a.tracker.MarkRoomActivity("checkout")
			return StepRoomObjectApproach(sess, eng, act, servo, img, lay, eng.TermList("hilbert.room_checkout"), nav)
		case matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_event")):
			a.tracker.MarkRoomActivity("event")
			return StepRoomObjectApproach(sess, eng, act, servo, img, lay, eng.TermList("hilbert.room_event"), nav)
		case matchKWAt(eng, img, lay.ROIs["room_objective"], contract.AnchorLeft, lay.Keywords("room_transition")):
			a.tracker.CommitPendingRoomOnTransition()
			if nav.BlindTurns >= 14 {
				_ = a.bus.TapKey(sess, platform.VKEscape, 0)
				nav.Reset()
				return true
			}
			if p.UseShop && (matchKW(eng, img, lay.ROIs["door_scan"], lay.Keywords("room_shop")) ||
				matchKW(eng, img, lay.ROIs["interact_prompt"], lay.Keywords("room_shop"))) {
				if matchKW(eng, img, lay.ROIs["interact_prompt"], eng.TermList("hilbert.shop_interact")) {
					_ = act.TapInteract(sess)
					_ = sess.SleepInterruptible(900 * time.Millisecond)
					return true
				}
				return StepRoomObjectApproach(sess, eng, act, servo, img, lay, lay.Keywords("room_shop"), nav)
			}
			return StepRoomDoorTransition(sess, eng, act, servo, img, lay, p.RouteStrategy, nav)
		default:
			a.tracker.MarkRoomActivity("combat")
			return StepRoomObjectApproach(sess, eng, act, servo, img, lay, eng.TermList("hilbert.room_combat"), nav)
		}
	})
}

// SelectCardAction 实现 RunHilbert_SelectCard CustomAction 原子动作：
// 负责催化剂 / 礼宾卡 / 纪念品协同评分选卡、[R] 刷新与补给商店选购。
type SelectCardAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	bus     *platform.InputBus
	tracker *RuntimeTracker
}

func NewSelectCardAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus, tracker *RuntimeTracker) *SelectCardAction {
	return &SelectCardAction{cfg: cfg, paths: paths, diag: diag, bus: bus, tracker: tracker}
}

var _ maa.CustomActionRunner = (*SelectCardAction)(nil)

func (a *SelectCardAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	p := decodeRunAttach(sess, arg)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	img, err := sess.Capture()
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	syns := LoadCharacterSynergies(a.paths.DataPath())
	avatarMatcher, _ := vision.LoadAvatarMatcher(filepath.Join(a.paths.ResourceRoot(), "base", "image", "avatars"))
	_, carry := DetectCarrySynergy(img, avatarMatcher, syns, c3.ResolveLayout(sess))

	switch {
	case matchKW(eng, img, lay.ROIs["modal_title"], lay.Keywords("shop_screen")):
		a.tracker.ResetNav()
		handleShopModal(sess, a.bus, eng, lay, carry)
		a.tracker.RecordCurrentRoomClearedOnce("shop")
		return true
	case matchKW(eng, img, lay.ROIs["modal_title"], lay.Keywords("catalyst_pick")):
		a.tracker.ResetNav()
		if handleSmartCardPick(sess, a.bus, eng, img, lay, p, carry, true) {
			a.tracker.RecordCurrentRoomClearedOnce("catalyst")
		}
		return true
	case matchKW(eng, img, lay.ROIs["modal_title"], lay.Keywords("courtesy_pick")) ||
		matchKW(eng, img, lay.ROIs["modal_title"], lay.Keywords("souvenir_pick")):
		a.tracker.ResetNav()
		if handleSmartCardPick(sess, a.bus, eng, img, lay, p, carry, false) {
			a.tracker.RecordCurrentRoomClearedOnce("support")
		}
		return true
	}
	return false
}

// CombatKernelAction 实现 RunHilbert_CombatKernel CustomAction 原子动作：
// 驱动旅馆房间内的有界实时战斗内核（CombatKernel）。
type CombatKernelAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	bus     *platform.InputBus
	tracker *RuntimeTracker
}

func NewCombatKernelAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus, tracker *RuntimeTracker) *CombatKernelAction {
	return &CombatKernelAction{cfg: cfg, paths: paths, diag: diag, bus: bus, tracker: tracker}
}

var _ maa.CustomActionRunner = (*CombatKernelAction)(nil)

func (a *CombatKernelAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	p := decodeRunAttach(sess, arg)
	if p.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		return false
	}
	img, err := sess.Capture()
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	c3Lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, sess.Config().C3, c3Lay)
	servo := c3.NewCameraServo(act, c3.NewCompassSensor(c3Lay), sess.Config().C3.Camera, sess.Paths().UserDataDir)
	kernel := c3.NewCombatKernel(act, c3.NewQTESensor(eng, c3Lay), c3.NewRadarSensor(c3Lay), servo, sess.Config().C3.Combat)
	syns := LoadCharacterSynergies(a.paths.DataPath())
	avatarMatcher, _ := vision.LoadAvatarMatcher(filepath.Join(a.paths.ResourceRoot(), "base", "image", "avatars"))
	matches := c3.ScanSquadWheel(img, avatarMatcher, c3Lay)
	squadRoles := BuildSquadRolesFromSynergies(syns, matches)
	slot, syn := DetectCarrySynergyFromMatches(matches, syns)
	if p.MainDPSSlot > 0 {
		slot = p.MainDPSSlot
	}
	mainCharID := syn.ID
	if slot >= 1 && slot <= 4 && matches[slot-1].Hit {
		mainCharID = matches[slot-1].CharID
	}
	cue := c3.StartLiveSilverCueSensor(sess)
	if cue != nil {
		defer cue.Close()
	}
	out, kErr := kernel.Run(sess, c3.CombatKernelConfig{
		Timeout:         time.Duration(max(p.CombatTimeoutS, 20.0) * float64(time.Second)),
		Mode:            c3.CombatModeSimplifiedAssist,
		ArenaMinimap:    true,
		MainDPSSlot:     slot,
		MainDPSCharID:   mainCharID,
		SquadRoles:      squadRoles,
		AvatarMatcher:   avatarMatcher,
		IncludeSkill:    true,
		IncludeUltimate: true,
		SilverCue:       cue,
		CheckTerminal: func(f *image.RGBA, _ int) (c3.CombatOutcome, bool) {
			if !matchKWAt(eng, f, lay.ROIs["combat_objective"], contract.AnchorLeft, lay.Keywords("combat_active")) {
				return c3.CombatVictory, true
			}
			return "", false
		},
	})
	cleared, maxRooms := 0, p.MaxRooms
	if out == c3.CombatVictory {
		cleared, maxRooms = a.tracker.RecordCombatVictory()
	} else {
		a.tracker.ResetNav()
	}
	reached, _, _ := a.tracker.QuotaReached()
	a.diag.Emit("hilbert", "combat_finished", map[string]any{
		"outcome":       out,
		"rooms_cleared": cleared,
		"max_rooms":     maxRooms,
		"quota_reached": reached,
	})
	return kErr == nil
}
