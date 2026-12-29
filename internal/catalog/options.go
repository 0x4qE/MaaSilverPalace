package catalog

import (
	"fmt"
	"strconv"
	"strings"
)

func buildInputSubstitutions(opt map[string]any, rawChoice any) map[string]any {
	subst := map[string]any{}
	inputs, _ := opt["inputs"].([]any)
	choiceMap, _ := rawChoice.(map[string]any)
	for _, raw := range inputs {
		inp, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := inp["name"].(string)
		if name == "" {
			continue
		}
		var val any
		if choiceMap != nil {
			val = choiceMap[name]
		}
		if val == nil {
			val = inp["default"]
		}
		pipeType, _ := inp["pipeline_type"].(string)
		subst["{"+name+"}"] = coercePipelineType(val, pipeType)
	}
	return subst
}

func coercePipelineType(val any, pipeType string) any {
	if val == nil {
		return ""
	}
	switch strings.ToLower(pipeType) {
	case "int":
		switch v := val.(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return i
			}
		}
		return 0
	case "bool":
		switch v := val.(type) {
		case bool:
			return v
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err == nil {
				return b
			}
		case float64:
			return v != 0
		case int:
			return v != 0
		}
		return false
	default:
		switch v := val.(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		default:
			return fmt.Sprint(v)
		}
	}
}

func buildHotkeySubstitutions(optKey string, opt map[string]any, rawChoice any, allChoices map[string]any) (map[string]any, error) {
	subst := map[string]any{}

	// PI v2.8.0+ 多键数组："hotkeys": [{"name": "KeymapInteract", "default": "F"}, ...]
	if items := extractHotkeyItems(opt["hotkeys"]); len(items) > 0 {
		choiceMap := toAnyMap(rawChoice)
		for _, item := range items {
			name, _ := item["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			var rawVal any
			if choiceMap != nil {
				rawVal = choiceMap[name]
			}
			if rawVal == nil && len(items) == 1 && name == optKey {
				rawVal = rawChoice
			}
			if rawVal == nil && allChoices != nil && name != optKey {
				rawVal = allChoices[name]
			}
			chosenKey := extractHotkeyKey(rawVal)
			if chosenKey == "" {
				chosenKey = extractHotkeyKey(item["default"])
			}
			if chosenKey == "" {
				continue
			}
			if err := putHotkeySubstitutions(subst, optKey+"."+name, name, chosenKey); err != nil {
				return nil, err
			}
		}
		return subst, nil
	}

	// 单键顶层 "default" 兼容路径。
	chosenKey := extractHotkeyKey(rawChoice)
	if chosenKey == "" {
		chosenKey = extractHotkeyKey(opt["default"])
	}
	if chosenKey == "" {
		return subst, nil
	}
	if err := putHotkeySubstitutions(subst, optKey, optKey, chosenKey); err != nil {
		return nil, err
	}
	return subst, nil
}

func extractHotkeyItems(raw any) []map[string]any {
	switch list := raw.(type) {
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case []map[string]any:
		return list
	default:
		return nil
	}
}

func toAnyMap(raw any) map[string]any {
	switch m := raw.(type) {
	case map[string]any:
		return m
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	default:
		return nil
	}
}

func extractHotkeyKey(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if p, ok := v["primary"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
		if k, ok := v["key"].(string); ok && strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
	case map[string]string:
		if p := strings.TrimSpace(v["primary"]); p != "" {
			return p
		}
		if k := strings.TrimSpace(v["key"]); k != "" {
			return k
		}
	}
	return ""
}

func putHotkeySubstitutions(subst map[string]any, errLabel, name, chosenKey string) error {
	parts := strings.Split(chosenKey, "+")
	if len(parts) > 1 {
		trimmed := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				trimmed = append(trimmed, p)
			}
		}
		if len(trimmed) > 1 {
			primaryName := trimmed[len(trimmed)-1]
			primaryVK, ok := ResolveHotkeyVK(primaryName)
			if !ok {
				return fmt.Errorf("选项 %s 的按键 %q 无法映射为 Win32 VK 码", errLabel, chosenKey)
			}
			subst["{"+name+"}"] = primaryVK
			subst["{"+name+".primary}"] = primaryVK
			for i, mod := range trimmed[:len(trimmed)-1] {
				modVK, ok := ResolveHotkeyVK(mod)
				if !ok {
					return fmt.Errorf("选项 %s 的修饰键 %q 无法映射为 Win32 VK 码", errLabel, mod)
				}
				subst[fmt.Sprintf("{%s.modifier%d}", name, i+1)] = modVK
			}
			return nil
		}
	}
	vk, ok := ResolveHotkeyVK(chosenKey)
	if !ok {
		return fmt.Errorf("选项 %s 的按键 %q 无法映射为 Win32 VK 码", errLabel, chosenKey)
	}
	subst["{"+name+"}"] = vk
	subst["{"+name+".primary}"] = vk
	return nil
}

// ResolveHotkeyVK 将常见按键名称映射为 Win32 虚拟键码。
func ResolveHotkeyVK(name string) (int, bool) {
	key := strings.ToUpper(strings.TrimSpace(name))
	if key == "" {
		return 0, false
	}
	if len(key) == 1 {
		ch := key[0]
		if ch >= 'A' && ch <= 'Z' {
			return int(ch), true
		}
		if ch >= '0' && ch <= '9' {
			return int(ch), true
		}
	}
	switch key {
	case "SPACE", "SPACEBAR":
		return 0x20, true
	case "ESC", "ESCAPE":
		return 0x1B, true
	case "ENTER", "RETURN":
		return 0x0D, true
	case "TAB":
		return 0x09, true
	case "SHIFT", "LSHIFT":
		return 0x10, true
	case "CTRL", "CONTROL", "LCTRL":
		return 0x11, true
	case "ALT", "MENU", "LALT":
		return 0x12, true
	case "BACKSPACE", "BS":
		return 0x08, true
	case "LEFT":
		return 0x25, true
	case "UP":
		return 0x26, true
	case "RIGHT":
		return 0x27, true
	case "DOWN":
		return 0x28, true
	}
	if strings.HasPrefix(key, "F") && len(key) <= 3 {
		if num, err := strconv.Atoi(key[1:]); err == nil && num >= 1 && num <= 12 {
			return 0x70 + (num - 1), true
		}
	}
	return 0, false
}

func substitutePlaceholders(v any, subst map[string]any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = substitutePlaceholders(item, subst)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = substitutePlaceholders(item, subst)
		}
		return out
	case string:
		if exact, ok := subst[val]; ok {
			return exact
		}
		s := val
		for placeholder, replacement := range subst {
			if strings.Contains(s, placeholder) {
				s = strings.ReplaceAll(s, placeholder, fmt.Sprint(replacement))
			}
		}
		return s
	default:
		return v
	}
}
