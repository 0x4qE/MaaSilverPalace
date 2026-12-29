package c3

import (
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
