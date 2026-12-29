package cli

import (
	"flag"
	"io"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/catalog"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/combat"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/dailies"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// runDailyInspect 输出 interface.json 汇总后的日常任务元数据清单。
func runDailyInspect(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("daily inspect", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	payload := buildDailyInspectPayload()
	return emitResult(stdout, *asJSON, "daily.inspect", payload, nil)
}

// runCombatList 列出 data/combat 下的所有历练分类与关卡清单。
func runCombatList(rt *host.Runtime, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("combat list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	cat, cErr := combat.LoadCatalog(rt.Paths.DataPath())
	if cErr != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "combat.list", nil, cErr)
	}
	return emitResult(stdout, *asJSON, "combat.list", map[string]any{
		"categories": len(cat.Categories),
		"stages":     cat.Stages,
	}, nil)
}

func buildDailyInspectPayload() map[string]any {
	paths := platform.DiscoverPaths("", "")
	doc, err := catalog.LoadProject(resolveInterfacePath(paths))
	if err != nil || len(doc.Task) == 0 {
		return map[string]any{
			"daily_tasks": dailies.BuiltinTasks,
		}
	}
	tasks := make([]map[string]any, 0, len(doc.Task))
	for _, t := range doc.Task {
		name, _ := t["name"].(string)
		entry, _ := t["entry"].(string)
		defaultCheck, _ := t["default_check"].(bool)
		item := map[string]any{
			"task_name":       name,
			"entry":           entry,
			"default_enabled": defaultCheck,
		}
		if spec, ok := dailies.LookupTask(name); ok {
			item["key"] = spec.Key
			item["summary"] = spec.Summary
			item["zero_stamina"] = spec.ZeroStamina
			if len(spec.Aliases) > 0 {
				item["aliases"] = spec.Aliases
			}
		}
		if ctrls := toStringSlice(t["controller"]); len(ctrls) > 0 {
			item["controllers"] = ctrls
		}
		if res := toStringSlice(t["resource"]); len(res) > 0 {
			item["resources"] = res
		}
		if groups := toStringSlice(t["group"]); len(groups) > 0 {
			item["groups"] = groups
		}
		if opts := toStringSlice(t["option"]); len(opts) > 0 {
			item["options"] = opts
		}
		tasks = append(tasks, item)
	}
	return map[string]any{
		"interface_version": doc.InterfaceVersion,
		"project_version":   doc.Version,
		"tasks_count":       len(tasks),
		"daily_tasks":       tasks,
	}
}

func toStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			if s, ok := elem.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
