package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/catalog"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func resolveInterfacePath(paths platform.Paths) string {
	path := paths.InstallPath("interface.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(paths.InstallDir, "assets", "interface.json")
	}
	return path
}

func selectTaskController(doc *catalog.OrderedDoc, taskName, explicitController string) (controllerName string, foreground bool) {
	if explicit := strings.TrimSpace(explicitController); explicit != "" {
		return explicit, explicit != "Win32-Background" && explicit != "MacOS-Background"
	}
	if doc.TaskSupportsController(taskName, "Win32-Background") {
		return "Win32-Background", false
	}
	return "Win32-Front", true
}

// ProjectTask 根据 interface.json 与当前控制器/资源环境将任务名和选项投影为 LiveTaskRequest。
func ProjectTask(rt *host.Runtime, name string, choices map[string]any, extra map[string]any) (host.LiveTaskRequest, error) {
	doc, err := catalog.LoadProject(resolveInterfacePath(rt.Paths))
	if err != nil {
		return host.LiveTaskRequest{}, contract.WrapFault(contract.ErrConfigInvalid, "读取任务清单", err)
	}
	controllerName, foreground := selectTaskController(doc, name, rt.Paths.Controller.Name)
	resourceName := rt.Paths.Resource.Name
	entry, _, override, err := doc.ResolveTask(name, controllerName, resourceName, choices)
	if err != nil {
		return host.LiveTaskRequest{}, contract.WrapFault(contract.ErrConfigInvalid, "解析任务选项", err)
	}
	catalog.MergeOverrides(override, extra)
	raw, err := json.Marshal(override)
	channel, _ := choices["StartGame_Channel"].(string)
	return host.LiveTaskRequest{Entry: entry, Foreground: foreground, Channel: contract.ParseChannelID(channel), OverrideJSON: string(raw), Timeout: 2 * time.Hour}, err
}
