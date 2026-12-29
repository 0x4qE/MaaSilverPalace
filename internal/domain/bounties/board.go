package bounties

import (
	"encoding/json"
	"image"
	"maps"
	"sync"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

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

// NewRuntimeTracker 创建悬赏运行时配额追踪器。
func NewRuntimeTracker() *RuntimeTracker {
	return &RuntimeTracker{triedSmallIdx: map[int]bool{}}
}

// Reset 重置单次任务周期内的悬赏计数与已尝试槽位记录。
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
	maps.Copy(cp, rt.triedSmallIdx)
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

// NewInitAction 创建悬赏初始化自定义动作。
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

// DetailNodeCandidate 描述悬赏详情页中的一个小悬赏候选节点。
type DetailNodeCandidate struct {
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

// ChooseDetailTarget 按悬赏范围与配额上限从候选中选择下一个小悬赏或大悬赏目标。
func ChooseDetailTarget(p RunParams, lay Layout, cands []DetailNodeCandidate, smallUsed, bigUsed int, triedSmall map[int]bool) (kind string, idx int, pt [2]int, ok bool) {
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

// NewSelectNodeRecognition 创建悬赏详情页选点自定义识别器。
func NewSelectNodeRecognition(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, tracker *RuntimeTracker) *SelectNodeRecognition {
	return &SelectNodeRecognition{cfg: cfg, paths: paths, diag: diag, tracker: tracker}
}

var _ maa.CustomRecognitionRunner = (*SelectNodeRecognition)(nil)

// DetailEvalOutcome 记录悬赏详情页节点评估与完结判定结果。
type DetailEvalOutcome struct {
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
		if matchKW(eng, img, compROI, lay.Keywords("node_complete")) {
			continue
		}
		return i, pos, true
	}
	return -1, [2]int{}, false
}

// EvaluateDetailNode 评估悬赏详情页是否满足完结条件或返回下一个可点击目标节点。
func EvaluateDetailNode(
	eng *vision.Engine,
	img *image.RGBA,
	lay Layout,
	p RunParams,
	completeMode bool,
	smallUsed, bigUsed int,
	tried map[int]bool,
) DetailEvalOutcome {
	if completeMode && !IsSmallOnlyScope(p) && !isQuotaComplete(p, smallUsed, bigUsed) {
		return DetailEvalOutcome{}
	}
	if !matchKWAt(eng, img, lay.ROIs["detail_header"], contract.AnchorLeft, lay.Keywords("detail_page")) {
		return DetailEvalOutcome{}
	}
	if matchKW(eng, img, lay.ROIs["target_panel_action"], lay.Keywords("panel_track")) {
		return DetailEvalOutcome{}
	}

	if completeMode {
		if isQuotaComplete(p, smallUsed, bigUsed) {
			return DetailEvalOutcome{Hit: true, Complete: true, OnDetailPage: true}
		}
		// small_only 且小悬赏计数未达 MaxSmall：仅扫描板上是否还有未完成且未尝试的小悬赏；若全部完成则完结退出。
		if _, _, hasMore := findNextSmallCandidate(eng, img, lay, tried); !hasMore {
			return DetailEvalOutcome{Hit: true, Complete: true, OnDetailPage: true}
		}
		return DetailEvalOutcome{OnDetailPage: true}
	}

	var cands []DetailNodeCandidate
	if smallUsed < max(p.MaxSmall, 1) {
		if idx, pos, ok := findNextSmallCandidate(eng, img, lay, tried); ok {
			cands = []DetailNodeCandidate{{Index: idx, Pos: pos, HasMarker: true, Completed: false}}
		}
	}
	kind, idx, pt, ok := ChooseDetailTarget(p, lay, cands, smallUsed, bigUsed, tried)
	if !ok {
		return DetailEvalOutcome{OnDetailPage: true}
	}
	return DetailEvalOutcome{Hit: true, OnDetailPage: true, Kind: kind, Index: idx, Pos: pt}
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
	out := EvaluateDetailNode(eng, img, lay, p, mode.Complete, smallUsed, bigUsed, tried)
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

type bountySelection struct {
	Kind  string `json:"kind"`
	Index int    `json:"index"`
	Scope string `json:"scope"`
}

// BountyNodeAction 实现 RunBounties_ExecuteNode 自定义动作，承担两阶段悬赏配额提交：
//   - 选点阶段（params.Kind 为空）：解析 RunBounties_SelectNode 传入的候选明细，点击识别框并登记 pending；
//   - 结算阶段（params.Kind 非空）：点击结算按钮并原子提交 pending 至小/大悬赏已达配额与已尝试索引表。
//
// 因需跨节点维护 pending->commit 事务配额（纯 Pipeline 无法读清计数或传递结构化选点状态），故保留为 CustomAction。
type BountyNodeAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	tracker *RuntimeTracker
}

var _ maa.CustomActionRunner = (*BountyNodeAction)(nil)

// NewBountyNodeAction 创建悬赏选点与配额提交自定义动作。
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
