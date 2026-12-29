package scarletgambit

import (
	"slices"
	"strings"
	"sync"
)

type SessionConfig struct {
	Difficulty         int    `json:"difficulty"`
	AutoMaxDifficulty  bool   `json:"auto_max_difficulty"`
	Character          string `json:"character"`
	Runs               int    `json:"runs"`
	ProgressionMode    string `json:"progression_mode"` // "single" | "climb_difficulties" | "climb_all_characters"
	SkipCleared        bool   `json:"skip_cleared"`
	MaxRetriesOnDefeat int    `json:"max_retries_on_defeat"`
	FinaleMode         string `json:"finale_mode"`
	ClaimRewards       bool   `json:"claim_rewards"`
	FreeTimeRefill     string `json:"free_time_refill"`
	DryRun             bool   `json:"dry_run"`
}

const (
	ProgressionSingle             = "single"
	ProgressionClimbDifficulties  = "climb_difficulties"
	ProgressionClimbAllCharacters = "climb_all_characters"
)

var defaultCharacterOrder = []string{
	"01_red_rose",
	"02_alf",
	"03_lorin",
	"04_bentham",
	"05_argos",
	"06_gratia",
}

// IsScheduleItemRefillAllowed 判断当前会话策略是否允许使用背包「行程计划表」补充空闲行程。
func IsScheduleItemRefillAllowed(cfg SessionConfig) bool {
	return strings.EqualFold(strings.TrimSpace(cfg.FreeTimeRefill), "schedule_item")
}

// NormalizeProgressionMode 规范化连续挑战模式（默认单关重复 single）。
func NormalizeProgressionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ProgressionClimbDifficulties:
		return ProgressionClimbDifficulties
	case ProgressionClimbAllCharacters:
		return ProgressionClimbAllCharacters
	default:
		return ProgressionSingle
	}
}

// DefaultMaxDifficultyForCharacter 返回角色默认最高难度（01 红蔷薇 8 关，02–06 角色 3 关；大厅读到 N/M 时以实测为准）。
func DefaultMaxDifficultyForCharacter(charID string) int {
	if charID == "" || charID == "01_red_rose" {
		return 8
	}
	return 3
}

// RuntimeTracker persists run-scoped Scarlet Gambit state (informants, hand levels, wax seals,
// remaining deck, round counters, shop state, and multi-difficulty/character progression cursors).
type RuntimeTracker struct {
	mu               sync.Mutex
	cfg              SessionConfig
	runsCompleted    int
	rerollsInShop    int
	runCounted       bool
	lastShopSlot     int
	lastShopInfo     int
	lastShopAttempts int
	shopBlacklist    map[int]bool

	// 连续挑战推图与失败重试状态游标。
	charQueue          []string
	charQueueIdx       int
	currentDifficulty  int
	charMaxDifficulty  int
	lobbyCleared       int
	hasLobbyCleared    bool
	consecutiveDefeats int
	needsCharSwitch    bool
	progressionDone    bool
	progressionCounted bool

	// Live run state carried across board & shop turns.
	characterID     string
	roundNum        int
	totalRounds     int
	deckRound       int
	playsInRound    int
	maxInformants   int
	maxPlays        int
	maxDiscards     int
	baseHandSize    int
	speedChecked    bool
	refillBlocked   bool
	observedTargets map[int]int
	informants      []ActiveInformant
	handLevels      map[HandTypeID]int
	handPlayCounts  map[HandTypeID]int
	waxSeals        []string
	remainingDeck   []Card
	destroyedCards  int
	addedCards      int
	waxSealsUsed    int
}

func NewRuntimeTracker() *RuntimeTracker {
	return &RuntimeTracker{
		cfg: SessionConfig{
			Difficulty:      1,
			Character:       "auto",
			Runs:            1,
			ProgressionMode: ProgressionSingle,
			SkipCleared:     true,
			FinaleMode:      "auto",
			ClaimRewards:    true,
			FreeTimeRefill:  "none",
		},
		currentDifficulty: 1,
		charMaxDifficulty: 8,
		lastShopSlot:      -1,
		shopBlacklist:     map[int]bool{},
		observedTargets:   map[int]int{},
		handLevels:        map[HandTypeID]int{},
		handPlayCounts:    map[HandTypeID]int{},
	}
}

func (rt *RuntimeTracker) Configure(cfg SessionConfig) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if cfg.Difficulty <= 0 {
		cfg.AutoMaxDifficulty = true
		cfg.Difficulty = 1
	}
	if cfg.Runs <= 0 {
		cfg.Runs = 1
	}
	if cfg.Character == "" {
		cfg.Character = "auto"
	}
	cfg.ProgressionMode = NormalizeProgressionMode(cfg.ProgressionMode)
	if cfg.MaxRetriesOnDefeat < 0 {
		cfg.MaxRetriesOnDefeat = 0
	}
	if cfg.FinaleMode == "" {
		cfg.FinaleMode = "auto"
	}
	if strings.TrimSpace(cfg.FreeTimeRefill) == "" {
		cfg.FreeTimeRefill = "none"
	}
	rt.cfg = cfg
	rt.runsCompleted = 0
	rt.lobbyCleared = 0
	rt.hasLobbyCleared = false
	rt.consecutiveDefeats = 0
	rt.needsCharSwitch = false
	rt.progressionDone = false
	rt.refillBlocked = false
	rt.currentDifficulty = cfg.Difficulty
	rt.charQueue = buildCharacterQueue(cfg)
	rt.charQueueIdx = 0
	if len(rt.charQueue) > 0 {
		rt.characterID = rt.charQueue[0]
		rt.charMaxDifficulty = DefaultMaxDifficultyForCharacter(rt.characterID)
	} else {
		rt.charMaxDifficulty = DefaultMaxDifficultyForCharacter(cfg.Character)
	}
	rt.resetRunLocked(nil)
}

func buildCharacterQueue(cfg SessionConfig) []string {
	if cfg.ProgressionMode != ProgressionClimbAllCharacters {
		if cfg.Character != "" && cfg.Character != "auto" {
			return []string{cfg.Character}
		}
		return nil
	}
	startIdx := 0
	if cfg.Character != "" && cfg.Character != "auto" {
		if idx := slices.Index(defaultCharacterOrder, cfg.Character); idx >= 0 {
			startIdx = idx
		}
	}
	return slices.Clone(defaultCharacterOrder[startIdx:])
}

// IsProgressionDone 返回连续推图队列是否已全部完成。
func (rt *RuntimeTracker) IsProgressionDone() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.progressionDone
}

// StopProgression 在空闲行程不足或补体耗尽时立即终止当前连续推图队列。
func (rt *RuntimeTracker) StopProgression() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.progressionDone = true
	rt.needsCharSwitch = false
}

// NeedsCharacterSwitch 返回当前角色难度已推完、需返回大厅切换下一角色的状态。
func (rt *RuntimeTracker) NeedsCharacterSwitch() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.needsCharSwitch
}

// MarkCharacterSwitchCompleted 在大厅已切到目标角色并准备点「挑战」进入关卡选择前清除切人标记，
// 防止进入新角色关卡选择页后再次触发返回大厅形成死循环。
func (rt *RuntimeTracker) MarkCharacterSwitchCompleted() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.needsCharSwitch = false
}

// CurrentTargetCharacter 返回当前目标角色 ID（空字符串表示遵循大厅当前选中角色）。
func (rt *RuntimeTracker) CurrentTargetCharacter() string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.charQueueIdx >= 0 && rt.charQueueIdx < len(rt.charQueue) {
		return rt.charQueue[rt.charQueueIdx]
	}
	if rt.cfg.Character != "" && rt.cfg.Character != "auto" {
		return rt.cfg.Character
	}
	return ""
}

// CurrentTargetDifficulty 返回当前应挑战的目标难度（单关模式固定为 cfg.Difficulty）。
func (rt *RuntimeTracker) CurrentTargetDifficulty() int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.cfg.ProgressionMode == ProgressionSingle {
		return rt.cfg.Difficulty
	}
	return max(rt.currentDifficulty, 1)
}

// SetCurrentDifficulty 在跳过已通关难度后同步当前实际开打的难度游标。
func (rt *RuntimeTracker) SetCurrentDifficulty(diff int) {
	if diff < 1 {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.currentDifficulty = diff
	rt.needsCharSwitch = false
}

// SetLobbyClearedProgress 记录大厅读取到的「已通关 N/M」进度，供自动最高已解锁难度（Auto MAX）直达最高可打难度。
func (rt *RuntimeTracker) SetLobbyClearedProgress(cleared, total int) {
	if total < 1 || total > 8 {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.charMaxDifficulty = total
	rt.lobbyCleared = max(min(cleared, total), 0)
	rt.hasLobbyCleared = true
}

// LobbyClearedProgress 返回大厅实测读取到的已通关数量与是否有效。
func (rt *RuntimeTracker) LobbyClearedProgress() (int, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.lobbyCleared, rt.hasLobbyCleared
}

// OnProgressionVictory 在连续推图模式下记录当前难度通关并推进游标（单局幂等），返回是否仍有后续任务。
func (rt *RuntimeTracker) OnProgressionVictory() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.consecutiveDefeats = 0
	if rt.cfg.ProgressionMode == ProgressionSingle {
		return rt.runsCompleted < rt.cfg.Runs
	}
	if rt.progressionCounted {
		return !rt.progressionDone
	}
	rt.progressionCounted = true
	maxDiff := rt.charMaxDifficulty
	if maxDiff < 1 {
		maxDiff = DefaultMaxDifficultyForCharacter(rt.characterID)
	}
	rt.currentDifficulty++
	if rt.currentDifficulty <= maxDiff {
		return true
	}
	return rt.advanceCharacterLocked()
}

// FinishCurrentCharacter 在当前角色全部通关、未解锁后续难度或被跳过时推进至下一角色；返回是否仍有剩余角色。
func (rt *RuntimeTracker) FinishCurrentCharacter() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.consecutiveDefeats = 0
	return rt.advanceCharacterLocked()
}

func (rt *RuntimeTracker) advanceCharacterLocked() bool {
	if rt.cfg.ProgressionMode != ProgressionClimbAllCharacters {
		rt.progressionDone = true
		rt.needsCharSwitch = false
		return false
	}
	rt.charQueueIdx++
	if rt.charQueueIdx >= len(rt.charQueue) {
		rt.progressionDone = true
		rt.needsCharSwitch = false
		return false
	}
	rt.characterID = rt.charQueue[rt.charQueueIdx]
	rt.charMaxDifficulty = DefaultMaxDifficultyForCharacter(rt.characterID)
	// 切换新角色时从难度 I 开始（若用户选择了不跳过已通关且起始难度在范围内，则遵循起始难度）。
	if !rt.cfg.SkipCleared && rt.cfg.Difficulty >= 1 && rt.cfg.Difficulty <= rt.charMaxDifficulty {
		rt.currentDifficulty = rt.cfg.Difficulty
	} else {
		rt.currentDifficulty = 1
	}
	rt.needsCharSwitch = true
	return true
}

// TryConsumeDefeatRetry 判断失败后是否允许原地重试（不计入局数、不推进难度）。
func (rt *RuntimeTracker) TryConsumeDefeatRetry() (bool, int) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.cfg.MaxRetriesOnDefeat <= 0 || rt.consecutiveDefeats >= rt.cfg.MaxRetriesOnDefeat {
		return false, rt.consecutiveDefeats
	}
	rt.consecutiveDefeats++
	return true, rt.consecutiveDefeats
}

// ResetDefeatRetries 在胜利或切关后清空连续失败计数。
func (rt *RuntimeTracker) ResetDefeatRetries() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.consecutiveDefeats = 0
}

func (rt *RuntimeTracker) ResetRun(cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.resetRunLocked(cat)
}

func (rt *RuntimeTracker) resetRunLocked(cat *Catalog) {
	rt.rerollsInShop = 0
	rt.runCounted = false
	rt.progressionCounted = false
	rt.lastShopSlot = -1
	rt.lastShopInfo = 0
	rt.lastShopAttempts = 0
	rt.shopBlacklist = map[int]bool{}
	rt.roundNum = 1
	activeDiff := rt.cfg.Difficulty
	if rt.cfg.ProgressionMode != ProgressionSingle && rt.currentDifficulty > 0 {
		activeDiff = rt.currentDifficulty
	}
	rt.totalRounds = totalRoundsForDifficulty(activeDiff, cat)
	rt.deckRound = 0
	rt.playsInRound = 0
	rt.maxInformants = 0
	rt.maxPlays = 0
	rt.maxDiscards = 0
	rt.baseHandSize = 0
	rt.speedChecked = false
	rt.observedTargets = map[int]int{}
	rt.informants = nil
	rt.handLevels = map[HandTypeID]int{}
	rt.handPlayCounts = map[HandTypeID]int{}
	rt.waxSeals = nil
	rt.remainingDeck = nil
	rt.destroyedCards = 0
	rt.addedCards = 0
	rt.waxSealsUsed = 0
	if rt.cfg.ProgressionMode == ProgressionSingle && rt.cfg.Character != "" && rt.cfg.Character != "auto" {
		rt.characterID = rt.cfg.Character
	} else if rt.characterID == "" {
		rt.characterID = "01_red_rose"
	}
}

func totalRoundsForDifficulty(diff int, cat *Catalog) int {
	if cat != nil {
		if spec, ok := cat.Difficulties[diff]; ok && spec.RegularRounds > 0 {
			return spec.RegularRounds
		}
	}
	return 0
}

func (rt *RuntimeTracker) SetDetectedCharacter(charID string) {
	if charID == "" {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.characterID = charID
	if rt.charQueueIdx >= 0 && rt.charQueueIdx < len(rt.charQueue) && rt.charQueue[rt.charQueueIdx] == charID {
		rt.needsCharSwitch = false
	}
}

func (rt *RuntimeTracker) NeedsSpeedCheck() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.speedChecked {
		return false
	}
	rt.speedChecked = true
	return true
}

func (rt *RuntimeTracker) MarkRefillBlocked() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.refillBlocked = true
}

func (rt *RuntimeTracker) IsRefillBlocked() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.refillBlocked
}
