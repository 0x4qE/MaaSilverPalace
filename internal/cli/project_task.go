package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/catalog"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
)

func projectTask(rt *host.Runtime, name string, choices map[string]any, extra map[string]any) (host.LiveTaskRequest, error) {
	path := rt.Paths.InstallPath("interface.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(rt.Paths.InstallDir, "assets", "interface.json")
	}
	doc, err := catalog.LoadProject(path)
	if err != nil {
		return host.LiveTaskRequest{}, contract.WrapFault(contract.ErrConfigInvalid, "读取任务清单", err)
	}
	controllerName := rt.Paths.Controller.Name
	resourceName := rt.Paths.Resource.Name
	entry, supportsCtrl, override, err := doc.ResolveTask(name, controllerName, resourceName, choices)
	if err != nil {
		return host.LiveTaskRequest{}, contract.WrapFault(contract.ErrConfigInvalid, "解析任务选项", err)
	}
	catalog.MergeOverrides(override, extra)
	raw, err := json.Marshal(override)
	channel, _ := choices["StartGame_Channel"].(string)
	foreground := supportsCtrl && controllerName != "Win32-Background"
	return host.LiveTaskRequest{Entry: entry, Foreground: foreground, Channel: contract.ParseChannelID(channel), OverrideJSON: string(raw), Timeout: 2 * time.Hour}, err
}
