package host

import (
	"encoding/json"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// CloseGameAction implements CloseGame_CloseDesktop CustomAction.
type CloseGameAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream
}

var _ maa.CustomActionRunner = (*CloseGameAction)(nil)

func (a *CloseGameAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	var param struct {
		DryRun        bool               `json:"dry_run"`
		CloseLauncher bool               `json:"close_launcher"`
		ExitTimeoutS  float64            `json:"exit_timeout_s"`
		Channel       contract.ChannelID `json:"channel"`
	}
	param.ExitTimeoutS = 10.0
	if rawCfg, nErr := sess.GetNodeJSON("CloseGame_Cfg"); nErr == nil && rawCfg != "" {
		var wrapper struct {
			Attach struct {
				CloseLauncher bool `json:"close_launcher"`
			} `json:"attach"`
		}
		if json.Unmarshal([]byte(rawCfg), &wrapper) == nil {
			param.CloseLauncher = wrapper.Attach.CloseLauncher
		}
	}
	if arg != nil && arg.CustomActionParam != "" {
		_ = json.Unmarshal([]byte(arg.CustomActionParam), &param)
	}
	timeout := time.Duration(max(param.ExitTimeoutS, 1.0) * float64(time.Second))
	closed, closeErr := platform.CloseClient(a.cfg, param.Channel, param.CloseLauncher, timeout, param.DryRun)
	if closeErr != nil {
		a.diag.Emit("host", "close_game_error", map[string]any{"err": closeErr.Error()})
		return false
	}
	return closed
}
