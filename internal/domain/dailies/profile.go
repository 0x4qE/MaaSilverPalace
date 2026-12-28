package dailies

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

type ProfileTask struct {
	Name             string                    `json:"name"`
	Enabled          *bool                     `json:"enabled,omitempty"`
	Options          map[string]any            `json:"options,omitempty"`
	PipelineOverride map[string]map[string]any `json:"pipeline_override,omitempty"`
}

func (t ProfileTask) IsEnabled() bool {
	return t.Enabled == nil || *t.Enabled
}

type DailyProfile struct {
	Schema        string        `json:"$schema,omitempty"`
	SchemaVersion int           `json:"schema_version"`
	Name          string        `json:"name,omitempty"`
	Description   string        `json:"description,omitempty"`
	ReturnWorld   bool          `json:"return_world"`
	Tasks         []ProfileTask `json:"tasks"`
}

type PlannedStep struct {
	TaskName         string                    `json:"task_name"`
	Entry            string                    `json:"entry"`
	Options          map[string]any            `json:"options,omitempty"`
	ZeroStamina      bool                      `json:"zero_stamina"`
	PipelineOverride map[string]map[string]any `json:"pipeline_override,omitempty"`
}

type ExecutionReport struct {
	Planned   []PlannedStep `json:"planned"`
	Completed []string      `json:"completed"`
	Failed    []string      `json:"failed,omitempty"`
	DryRun    bool          `json:"dry_run"`
	Stopped   bool          `json:"stopped"`
}

func DefaultProfile() DailyProfile {
	profile, err := PresetProfile("daily")
	if err != nil {
		panic(err)
	}
	return profile
}

// PresetProfile 从项目接口声明读取预设任务及选项。
func PresetProfile(name string) (DailyProfile, error) {
	preset := map[string]string{"daily": "DailyRoutine", "minigames": "Minigames", "prologue": "Prologue"}[name]
	if preset == "" {
		return DailyProfile{}, fmt.Errorf("未知预设 %s", name)
	}
	paths := platform.DiscoverPaths("", "")
	base := paths.InstallPath("tasks", "preset")
	if _, err := os.Stat(base); os.IsNotExist(err) {
		base = paths.InstallPath("assets", "tasks", "preset")
	}
	raw, err := os.ReadFile(filepath.Join(base, preset+".json"))
	if err != nil {
		return DailyProfile{}, err
	}
	var fragment struct {
		Presets []struct {
			Name  string `json:"name"`
			Tasks []struct {
				Name    string         `json:"name"`
				Enabled *bool          `json:"enabled"`
				Options map[string]any `json:"option"`
			} `json:"task"`
		} `json:"preset"`
	}
	if err := json.Unmarshal(raw, &fragment); err != nil {
		return DailyProfile{}, err
	}
	for _, item := range fragment.Presets {
		if item.Name != preset {
			continue
		}
		profile := DailyProfile{SchemaVersion: 1, Name: preset, ReturnWorld: true}
		for _, task := range item.Tasks {
			profile.Tasks = append(profile.Tasks, ProfileTask{
				Name: task.Name, Enabled: task.Enabled, Options: task.Options,
			})
		}
		return profile, nil
	}
	return DailyProfile{}, fmt.Errorf("项目接口中缺少预设 %s", preset)
}

func LoadProfile(path string) (DailyProfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DailyProfile{}, contract.WrapFault(contract.ErrConfigInvalid, fmt.Sprintf("read daily profile %s", path), err)
	}
	var prof DailyProfile
	if err := json.Unmarshal(raw, &prof); err != nil {
		return DailyProfile{}, contract.WrapFault(contract.ErrConfigInvalid, fmt.Sprintf("parse daily profile %s", path), err)
	}
	if prof.SchemaVersion != 1 || len(prof.Tasks) == 0 {
		return DailyProfile{}, contract.NewFault(contract.ErrConfigInvalid, "daily profile requires schema_version=1 and non-empty tasks")
	}
	return prof, nil
}

func WriteProfile(path string, prof DailyProfile, overwrite bool) error {
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("profile %s already exists (pass --overwrite)", path))
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(prof, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

func CompilePlan(prof DailyProfile, filterNames []string, allowStamina bool) ([]PlannedStep, error) {
	filter := map[string]bool{}
	for _, fn := range filterNames {
		if spec, ok := LookupTask(fn); ok {
			filter[spec.TaskName] = true
		} else {
			return nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown daily task %q", fn))
		}
	}

	var steps []PlannedStep
	for _, item := range prof.Tasks {
		spec, ok := LookupTask(item.Name)
		if !ok {
			return nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown task %q in daily profile", item.Name))
		}
		if len(filter) > 0 {
			if !filter[spec.TaskName] {
				continue
			}
		} else if !item.IsEnabled() {
			continue
		}
		if !spec.ZeroStamina && !allowStamina {
			return nil, contract.NewFault(
				contract.ErrSafetyRedlineBlocked,
				fmt.Sprintf("task %s consumes stamina; pass --allow-stamina to authorize", spec.TaskName),
			)
		}
		override := map[string]map[string]any{}
		for node, patch := range item.PipelineOverride {
			cloned := make(map[string]any, len(patch))
			for k, v := range patch {
				cloned[k] = v
			}
			override[node] = cloned
		}
		steps = append(steps, PlannedStep{
			TaskName:         spec.TaskName,
			Options:          item.Options,
			Entry:            spec.Entry,
			ZeroStamina:      spec.ZeroStamina,
			PipelineOverride: override,
		})
	}

	if prof.ReturnWorld && len(steps) > 0 {
		last := steps[len(steps)-1].TaskName
		if last != "ReturnMainWorld" && last != "CloseGame" {
			steps = append(steps, PlannedStep{
				TaskName:    "ReturnMainWorld",
				Entry:       "Scene_EnsureMainWorld",
				ZeroStamina: true,
			})
		}
	}
	return steps, nil
}

// ExecutePlan runs compiled steps sequentially using MaaEnd's stopping-aware FailureCollector pattern:
// manual stop exits quietly without false failure noise; individual step misses trigger /world/idle
// recovery and continue remaining claims.
func ExecutePlan(sess *platform.Session, steps []PlannedStep, dryRun bool) (ExecutionReport, error) {
	rep := ExecutionReport{Planned: steps, DryRun: dryRun}
	if dryRun || sess == nil {
		return rep, nil
	}
	for _, st := range steps {
		if sess.Stopping() {
			rep.Stopped = true
			return rep, nil
		}
		var detailErr error
		if len(st.PipelineOverride) > 0 {
			_, detailErr = sess.RunTask(st.Entry, st.PipelineOverride)
		} else {
			_, detailErr = sess.RunTask(st.Entry)
		}
		if sess.Stopping() {
			rep.Stopped = true
			return rep, nil
		}
		if detailErr != nil {
			if contract.IsRedline(detailErr) {
				return rep, detailErr
			}
			rep.Failed = append(rep.Failed, st.TaskName)
			_, _ = sess.RunTask("Scene_EnsureMainWorld")
			continue
		}
		rep.Completed = append(rep.Completed, st.TaskName)
	}
	if len(rep.Failed) > 0 {
		return rep, contract.NewFault(contract.ErrInternal, fmt.Sprintf("%d daily task(s) failed: %v", len(rep.Failed), rep.Failed))
	}
	return rep, nil
}
