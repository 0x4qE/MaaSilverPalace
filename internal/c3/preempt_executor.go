package c3

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	// Unified preemption priorities (higher value preempts lower value).
	PriorityParry      = 97
	PriorityDodge      = 96
	PriorityQTE        = 95
	PriorityHealSwitch = 90
	PriorityRotation   = 10

	// DefaultWarningMergeWindow merges simultaneous warnings from visual, audio, QTE, and radar channels.
	DefaultWarningMergeWindow = 210 * time.Millisecond
)

// WarningSource identifies which sensor channel raised an attack/combat warning.
type WarningSource string

const (
	WarningSourceSilverCueYellow WarningSource = "silver_cue_yellow"
	WarningSourceSilverCueRed    WarningSource = "silver_cue_red"
	WarningSourceQTEPrompt       WarningSource = "qte_prompt"
	WarningSourceRadarFlash      WarningSource = "radar_flash"
	WarningSourceHealSwitch      WarningSource = "heal_switch"
	WarningSourceRotation        WarningSource = "rotation"
)

// WarningEvent represents a single normalized combat event submitted to the single consumer arbiter.
type WarningEvent struct {
	Source    WarningSource
	Priority  int
	Timestamp time.Time
	Action    string // "parry" | "dodge" | "qte" | "heal_switch" | "rotation"
	Detail    string
}

// SingleConsumerArbiter guarantees every attack warning within a 210ms window
// (merging SilverCue yellow/red, QTE prompt, and radar flash) is consumed by
// EXACTLY ONE decision path, preventing double parries from parallel handlers.
type SingleConsumerArbiter struct {
	mu           sync.Mutex
	mergeWindow  time.Duration
	lastConsumed time.Time
	lastPriority int
	lastAction   string
	consumedCnt  int64
	droppedCnt   int64
}

func NewSingleConsumerArbiter(mergeWindow time.Duration) *SingleConsumerArbiter {
	if mergeWindow <= 0 {
		mergeWindow = DefaultWarningMergeWindow
	}
	return &SingleConsumerArbiter{mergeWindow: mergeWindow}
}

// Consume evaluates a single event and returns (event, true) if this arbiter awards it
// execution rights, or (zero, false) if it was deduplicated/suppressed within the merge window.
// A strictly higher-priority event inside the window can upgrade/preempt a lower one;
// an equal-or-lower priority event inside the window is dropped so no duplicate parry fires.
func (a *SingleConsumerArbiter) Consume(ev WarningEvent) (WarningEvent, bool) {
	if a == nil {
		return ev, true
	}
	if ev.Priority <= 0 {
		ev.Priority = PriorityForWarningSource(ev.Source)
	}
	if ev.Action == "" {
		ev.Action = ActionForPriority(ev.Priority)
	}
	now := ev.Timestamp
	if now.IsZero() {
		now = time.Now()
		ev.Timestamp = now
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.lastConsumed.IsZero() && now.Sub(a.lastConsumed) < a.mergeWindow {
		if ev.Priority <= a.lastPriority {
			a.droppedCnt++
			return WarningEvent{}, false
		}
		// Strictly higher priority (e.g. Parry 97 upgrading QTE 95 or Dodge 96) is allowed once.
		a.lastConsumed = now
		a.lastPriority = ev.Priority
		a.lastAction = ev.Action
		a.consumedCnt++
		return ev, true
	}

	a.lastConsumed = now
	a.lastPriority = ev.Priority
	a.lastAction = ev.Action
	a.consumedCnt++
	return ev, true
}

// ConsumeBatch merges a batch of concurrent sensor warnings from the same frame/window
// and emits EXACTLY ONE winning event (highest priority, deterministic tie-breaker).
func (a *SingleConsumerArbiter) ConsumeBatch(events []WarningEvent) (WarningEvent, bool) {
	if len(events) == 0 {
		return WarningEvent{}, false
	}
	var best WarningEvent
	for i, ev := range events {
		if ev.Priority <= 0 {
			ev.Priority = PriorityForWarningSource(ev.Source)
		}
		if ev.Action == "" {
			ev.Action = ActionForPriority(ev.Priority)
		}
		if i == 0 || ev.Priority > best.Priority {
			best = ev
		}
	}
	return a.Consume(best)
}

func (a *SingleConsumerArbiter) Stats() (consumed, dropped int64) {
	if a == nil {
		return 0, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.consumedCnt, a.droppedCnt
}

func PriorityForWarningSource(src WarningSource) int {
	switch src {
	case WarningSourceSilverCueYellow:
		return PriorityParry
	case WarningSourceSilverCueRed:
		return PriorityDodge
	case WarningSourceQTEPrompt:
		return PriorityQTE
	case WarningSourceRadarFlash:
		return PriorityDodge
	case WarningSourceHealSwitch:
		return PriorityHealSwitch
	default:
		return PriorityRotation
	}
}

func ActionForPriority(priority int) string {
	switch {
	case priority >= PriorityParry:
		return "parry"
	case priority >= PriorityDodge:
		return "dodge"
	case priority >= PriorityQTE:
		return "qte"
	case priority >= PriorityHealSwitch:
		return "heal_switch"
	default:
		return "rotation"
	}
}

// PreemptiveExecutor models ZZZ-OneDragon's OperationExecutor:
// active combat steps execute under a cancellable context.Context rather than blocking time.Sleep.
// Calling Preempt(newPriority) with newPriority > activePriority cancels the running step
// immediately and triggers ReleaseHeldKeys before returning so conflicting keys are never held
// across a parry, dodge, or character switch.
type PreemptiveExecutor struct {
	mu             sync.Mutex
	activePriority int
	activeName     string
	activeCancel   context.CancelFunc
	heldKeys       map[int]struct{}
	releaseKeyFn   func(vk int) error
	lastPreemptAt  time.Time
	preemptCount   int64
}

func NewPreemptiveExecutor(releaseKeyFn func(vk int) error) *PreemptiveExecutor {
	return &PreemptiveExecutor{
		heldKeys:     make(map[int]struct{}),
		releaseKeyFn: releaseKeyFn,
	}
}

func (e *PreemptiveExecutor) SetReleaseKeyFunc(fn func(vk int) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseKeyFn = fn
}

func (e *PreemptiveExecutor) ActivePriority() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.activePriority
}

func (e *PreemptiveExecutor) ActiveName() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.activeName
}

func (e *PreemptiveExecutor) PreemptCount() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.preemptCount
}

// TrackKeyDown registers a key as currently held so ReleaseOwnedKeys can unwind it on preemption.
func (e *PreemptiveExecutor) TrackKeyDown(vk int) {
	if e == nil || vk == 0 {
		return
	}
	e.mu.Lock()
	e.heldKeys[vk] = struct{}{}
	e.mu.Unlock()
}

// TrackKeyUp removes a key from the tracked held set.
func (e *PreemptiveExecutor) TrackKeyUp(vk int) {
	if e == nil || vk == 0 {
		return
	}
	e.mu.Lock()
	delete(e.heldKeys, vk)
	e.mu.Unlock()
}

// ReleaseOwnedKeys releases every tracked held combat key.
func (e *PreemptiveExecutor) ReleaseOwnedKeys() []int {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if len(e.heldKeys) == 0 {
		e.mu.Unlock()
		return nil
	}
	keys := make([]int, 0, len(e.heldKeys))
	for vk := range e.heldKeys {
		keys = append(keys, vk)
		delete(e.heldKeys, vk)
	}
	fn := e.releaseKeyFn
	e.mu.Unlock()

	if fn != nil {
		for _, vk := range keys {
			_ = fn(vk)
		}
	}
	return keys
}

// Preempt immediately cancels the currently running step if newPriority > activePriority
// and releases all tracked held combat keys before returning.
func (e *PreemptiveExecutor) Preempt(newPriority int) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	if e.activeCancel == nil || newPriority <= e.activePriority {
		e.mu.Unlock()
		return false
	}
	cancel := e.activeCancel
	e.activeCancel = nil
	e.activePriority = 0
	e.activeName = ""
	e.lastPreemptAt = time.Now()
	e.preemptCount++
	e.mu.Unlock()

	cancel()
	e.ReleaseOwnedKeys()
	return true
}

// ExecStep runs fn with a derived cancellable context at the given priority.
// If another step is active with lower priority, it is preempted first.
// If another step is active with >= priority, returns (false, nil) without colliding.
func (e *PreemptiveExecutor) ExecStep(parent context.Context, priority int, name string, fn func(ctx context.Context) error) (bool, error) {
	if parent == nil {
		parent = context.Background()
	}
	e.mu.Lock()
	if e.activeCancel != nil {
		if priority <= e.activePriority {
			e.mu.Unlock()
			return false, nil
		}
		prevCancel := e.activeCancel
		e.activeCancel = nil
		e.preemptCount++
		e.lastPreemptAt = time.Now()
		e.mu.Unlock()

		prevCancel()
		e.ReleaseOwnedKeys()
		e.mu.Lock()
	}

	stepCtx, cancel := context.WithCancel(parent)
	e.activePriority = priority
	e.activeName = strings.TrimSpace(name)
	e.activeCancel = cancel
	e.mu.Unlock()

	defer func() {
		cancel()
		e.mu.Lock()
		if e.activeName == strings.TrimSpace(name) && e.activePriority == priority {
			e.activeCancel = nil
			e.activePriority = 0
			e.activeName = ""
		}
		e.mu.Unlock()
	}()

	err := fn(stepCtx)
	return true, err
}

// SleepContext waits for d or returns immediately with ctx.Err() when cancelled.
func SleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// HoldKeyContext presses vk down, waits up to hold with ctx cancellation, and always releases vk.
func (e *PreemptiveExecutor) HoldKeyContext(ctx context.Context, vk int, hold time.Duration, downFn, upFn func(vk int) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if downFn != nil {
		if err := downFn(vk); err != nil {
			return err
		}
	}
	e.TrackKeyDown(vk)
	defer func() {
		e.TrackKeyUp(vk)
		if upFn != nil {
			_ = upFn(vk)
		}
	}()
	return SleepContext(ctx, hold)
}
