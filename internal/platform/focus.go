package platform

import (
	"encoding/json"
	"sync"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"
)

const focusNodeName = "_GO_SERVICE_FOCUS_"

var (
	focusThrottleMu   sync.Mutex
	focusThrottleLast = map[string]time.Time{}
)

func emitFocusWithDisplay(ctx *maa.Context, content string, display string) {
	if ctx == nil || content == "" {
		return
	}
	payload := map[string]any{
		focusNodeName: map[string]any{
			"recognition": "DirectHit",
			"action":      "DoNothing",
			"focus": map[string]any{
				"Node.Action.Starting": map[string]any{
					"content": content,
					"display": display,
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = ctx.RunAction(focusNodeName, maa.Rect{}, "", string(raw))
}

// EmitFocus sends a user-visible log message to the host UI via MaaEnd's _GO_SERVICE_FOCUS_ node.
func EmitFocus(ctx *maa.Context, content string) {
	emitFocusWithDisplay(ctx, content, "log")
}

// EmitFocusThrottle sends a throttled focus message at most once per interval per content key.
func EmitFocusThrottle(ctx *maa.Context, interval time.Duration, content string) {
	if ctx == nil || content == "" {
		return
	}
	if interval <= 0 {
		EmitFocus(ctx, content)
		return
	}
	now := time.Now()
	focusThrottleMu.Lock()
	last, seen := focusThrottleLast[content]
	if seen && now.Sub(last) < interval {
		focusThrottleMu.Unlock()
		return
	}
	focusThrottleLast[content] = now
	focusThrottleMu.Unlock()
	EmitFocus(ctx, content)
}

// EmitFocusModal sends a prominent modal/toast notification via _GO_SERVICE_FOCUS_.
func EmitFocusModal(ctx *maa.Context, content string) {
	emitFocusWithDisplay(ctx, content, "toast")
}
