package platform

import (
	"encoding/json"

	maa "github.com/MaaXYZ/maa-framework-go/v4"
)

const focusNodeName = "_GO_SERVICE_FOCUS_"

// EmitFocus sends a user-visible log message to the host UI via MaaEnd's _GO_SERVICE_FOCUS_ node.
func EmitFocus(ctx *maa.Context, content string) {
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
					"display": "log",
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
