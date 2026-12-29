package catalog

import "slices"

import "fmt"

// TaskSupportsController 判断指定任务是否声明支持目标控制器名称。
func (doc *OrderedDoc) TaskSupportsController(name, controllerName string) bool {
	if doc == nil {
		return false
	}
	for _, t := range doc.Task {
		if t["name"] == name {
			return allowsFilter(t["controller"], controllerName)
		}
	}
	return false
}

// ResolveTask 解析任务入口、控制器兼容性以及合并后的 pipeline_override，
// 按 global_option -> task pipeline_override -> task option 顺序应用控制器/资源过滤与级联子选项。
func (doc *OrderedDoc) ResolveTask(
	name string,
	controllerName string,
	resourceName string,
	choices map[string]any,
) (entry string, supportsController bool, overrides map[string]any, err error) {
	if doc == nil {
		return "", false, nil, fmt.Errorf("nil project document")
	}
	var task map[string]any
	for _, t := range doc.Task {
		if t["name"] == name {
			task = t
			break
		}
	}
	if task == nil {
		return "", false, nil, fmt.Errorf("未知任务 %s", name)
	}

	supportsController = allowsFilter(task["controller"], controllerName)
	overrides = map[string]any{}

	applyOption := func(key string, visiting map[string]bool) error {
		return doc.applyResolveOption(key, controllerName, resourceName, choices, overrides, visiting)
	}

	// 全局选项优先于任务级 pipeline_override 与任务选项生效。
	for _, key := range doc.GlobalOption {
		if err := applyOption(key, map[string]bool{}); err != nil {
			return "", supportsController, nil, err
		}
	}
	if taskPatch, ok := task["pipeline_override"].(map[string]any); ok {
		MergeOverrides(overrides, deepCopyMap(taskPatch))
	}
	if keys, ok := task["option"].([]any); ok {
		for _, v := range keys {
			key, ok := v.(string)
			if !ok {
				continue
			}
			if err := applyOption(key, map[string]bool{}); err != nil {
				return "", supportsController, nil, err
			}
		}
	}

	entry, _ = task["entry"].(string)
	return entry, supportsController, overrides, nil
}

func allowsFilter(filter any, target string) bool {
	if filter == nil || target == "" {
		return true
	}
	list, ok := filter.([]any)
	if !ok {
		if sList, ok := filter.([]string); ok {
			if len(sList) == 0 {
				return true
			}
			return slices.Contains(sList, target)
		}
		return true
	}
	if len(list) == 0 {
		return true
	}
	for _, item := range list {
		if s, ok := item.(string); ok && s == target {
			return true
		}
	}
	return false
}

// MergeOverrides 递归合并 pipeline_override 映射，src 中的标量或嵌套键覆盖 dst。
func MergeOverrides(dst, src map[string]any) {
	for k, v := range src {
		incoming, ok := v.(map[string]any)
		if !ok {
			dst[k] = v
			continue
		}
		prior, ok := dst[k].(map[string]any)
		if !ok {
			prior = map[string]any{}
			dst[k] = prior
		}
		MergeOverrides(prior, incoming)
	}
}

func deepCopyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = deepCopyValue(v)
	}
	return out
}

func deepCopyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return deepCopyMap(val)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = deepCopyValue(item)
		}
		return out
	default:
		return v
	}
}

func (doc *OrderedDoc) applyResolveOption(
	key string,
	controllerName string,
	resourceName string,
	choices map[string]any,
	overrides map[string]any,
	visiting map[string]bool,
) error {
	if visiting[key] {
		return fmt.Errorf("选项 %s 存在循环引用", key)
	}
	opt, ok := doc.Option[key].(map[string]any)
	if !ok {
		return fmt.Errorf("未知选项 %s", key)
	}
	if !allowsFilter(opt["controller"], controllerName) || !allowsFilter(opt["resource"], resourceName) {
		return nil
	}
	optType, _ := opt["type"].(string)
	if optType == "" {
		optType = "select"
	}
	switch optType {
	case "input":
		patch, _ := opt["pipeline_override"].(map[string]any)
		if len(patch) == 0 {
			return nil
		}
		resolved := substitutePlaceholders(patch, buildInputSubstitutions(opt, choices[key]))
		if rm, ok := resolved.(map[string]any); ok {
			MergeOverrides(overrides, rm)
		}
		return nil
	case "hotkey":
		patch, _ := opt["pipeline_override"].(map[string]any)
		if len(patch) == 0 {
			return nil
		}
		subst, err := buildHotkeySubstitutions(key, opt, choices[key], choices)
		if err != nil {
			return err
		}
		if rm, ok := substitutePlaceholders(patch, subst).(map[string]any); ok {
			MergeOverrides(overrides, rm)
		}
		return nil
	case "select", "switch", "checkbox":
		return doc.applyChoiceOption(key, opt, controllerName, resourceName, choices, overrides, visiting)
	default:
		return fmt.Errorf("选项 %s 类型 %q 不受支持", key, optType)
	}
}

func (doc *OrderedDoc) applyChoiceOption(
	key string,
	opt map[string]any,
	controllerName string,
	resourceName string,
	choices map[string]any,
	overrides map[string]any,
	visiting map[string]bool,
) error {
	choice := choices[key]
	if choice == nil {
		choice = opt["default_case"]
	}
	if choice == nil {
		return nil
	}
	var values []any
	switch v := choice.(type) {
	case []any:
		values = v
	case []string:
		values = make([]any, len(v))
		for i, s := range v {
			values[i] = s
		}
	default:
		values = []any{choice}
	}
	cases, _ := opt["cases"].([]any)
	visiting[key] = true
	defer delete(visiting, key)
	for _, value := range values {
		wanted, ok := value.(string)
		if !ok {
			return fmt.Errorf("选项 %s 的值无效", key)
		}
		if err := doc.applyMatchedCase(key, wanted, cases, controllerName, resourceName, choices, overrides, visiting); err != nil {
			return err
		}
	}
	return nil
}

func (doc *OrderedDoc) applyMatchedCase(
	key string,
	wanted string,
	cases []any,
	controllerName string,
	resourceName string,
	choices map[string]any,
	overrides map[string]any,
	visiting map[string]bool,
) error {
	for _, raw := range cases {
		c, _ := raw.(map[string]any)
		if c["name"] != wanted {
			continue
		}
		if patch, ok := c["pipeline_override"].(map[string]any); ok {
			MergeOverrides(overrides, deepCopyMap(patch))
		}
		children, _ := c["option"].([]any)
		for _, child := range children {
			childName, ok := child.(string)
			if !ok {
				return fmt.Errorf("选项 %s 的子选项无效", key)
			}
			if err := doc.applyResolveOption(childName, controllerName, resourceName, choices, overrides, visiting); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("选项 %s 不支持 %s", key, wanted)
}
