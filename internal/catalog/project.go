package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// OrderedLanguages 按确定性顺序序列化已声明的界面语系键（存在 zh_cn 时优先排在首位）。
type OrderedLanguages map[string]string

func (m OrderedLanguages) MarshalJSON() ([]byte, error) {
	ordered := make([]string, 0, len(m))
	if _, hasDefault := m[string(contract.LocaleZHCN)]; hasDefault {
		ordered = append(ordered, string(contract.LocaleZHCN))
	}
	var rest []string
	for k := range m {
		if k != string(contract.LocaleZHCN) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	ordered = append(ordered, rest...)

	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range ordered {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(m[k])
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// OrderedDoc 保持 PI v2/v3 interface.json 顶层字段的确定性输出顺序。
// MapSlice unmarshals either a single JSON object `{...}` or an array `[{...}]`,
// matching ProjectInterface V2 `interface_import.schema.json` (`oneOf: [object, array]`).
type MapSlice []map[string]any

func (ms *MapSlice) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*ms = nil
		return nil
	}
	if trimmed[0] == '[' {
		var arr []map[string]any
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return err
		}
		*ms = arr
		return nil
	}
	var single map[string]any
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return err
	}
	*ms = []map[string]any{single}
	return nil
}

type OrderedDoc struct {
	Import           []string         `json:"import,omitempty"`
	InterfaceVersion int              `json:"interface_version"`
	Languages        OrderedLanguages `json:"languages"`
	Name             string           `json:"name"`
	Icon             string           `json:"icon,omitempty"`
	GitHub           string           `json:"github,omitempty"`
	Version          string           `json:"version"`
	License          string           `json:"license"`
	Description      string           `json:"description"`
	Contact          string           `json:"contact,omitempty"`
	Welcome          any              `json:"welcome,omitempty"`
	MirrorChyanRID   string           `json:"mirrorchyan_rid,omitempty"`
	Multiplatform    bool             `json:"mirrorchyan_multiplatform,omitempty"`
	Controller       []map[string]any `json:"controller"`
	Resource         []map[string]any `json:"resource"`
	Agent            any              `json:"agent"`
	Group            MapSlice         `json:"group"`
	Task             MapSlice         `json:"task"`
	Option           map[string]any   `json:"option,omitempty"`
	GlobalOption     []string         `json:"global_option,omitempty"`
	Setting          MapSlice         `json:"setting,omitempty"`
	Preset           MapSlice         `json:"preset,omitempty"`
	Pretask          MapSlice         `json:"pretask,omitempty"`
}

// StripJSONC strips // line comments, /* */ block comments, and trailing commas outside JSON strings.
func StripJSONC(raw []byte) []byte {
	n := len(raw)
	noComments := make([]byte, 0, n)
	inStr := false
	escaped := false

	for i := 0; i < n; i++ {
		c := raw[i]
		if inStr {
			noComments = append(noComments, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < n {
			next := raw[i+1]
			if next == '/' {
				i += 2
				for i < n && raw[i] != '\n' {
					i++
				}
				if i < n && raw[i] == '\n' {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if next == '*' {
				i += 2
				for i+1 < n && (raw[i] != '*' || raw[i+1] != '/') {
					if raw[i] == '\n' {
						noComments = append(noComments, '\n')
					}
					i++
				}
				if i+1 < n {
					i++
				}
				continue
			}
		}
		noComments = append(noComments, c)
	}

	// Second pass: drop trailing commas immediately preceding '}' or ']' outside strings.
	out := make([]byte, 0, len(noComments))
	inStr = false
	escaped = false
	m := len(noComments)
	for i := 0; i < m; i++ {
		c := noComments[i]
		if inStr {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < m && isJSONWhitespace(noComments[j]) {
				j++
			}
			if j < m && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// LoadProject loads an interface.json (JSONC-safe) and merges all import fragments.
func LoadProject(interfacePath string) (*OrderedDoc, error) {
	doc := &OrderedDoc{}
	read := func(path string, dst *OrderedDoc) error {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		cleaned := StripJSONC(raw)
		if err := json.Unmarshal(cleaned, dst); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	if err := read(interfacePath, doc); err != nil {
		return nil, err
	}
	if doc.Option == nil {
		doc.Option = map[string]any{}
	}
	baseDir := filepath.Dir(interfacePath)
	for _, rel := range doc.Import {
		var fragment OrderedDoc
		if err := read(filepath.Join(baseDir, rel), &fragment); err != nil {
			return nil, err
		}
		doc.Task = append(doc.Task, fragment.Task...)
		doc.Preset = append(doc.Preset, fragment.Preset...)
		doc.Pretask = append(doc.Pretask, fragment.Pretask...)
		doc.GlobalOption = append(doc.GlobalOption, fragment.GlobalOption...)
		doc.Setting = append(doc.Setting, fragment.Setting...)
		for k, v := range fragment.Option {
			doc.Option[k] = v
		}
	}
	return doc, nil
}

// TaskSupportsController reports whether the named task declares support for controllerName.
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

// ResolveTask resolves a PI task entry, controller compatibility, and merged pipeline_override
// applying global_option -> task pipeline_override -> task options (select/switch/checkbox/input/hotkey)
// with PI v2.3.1 controller/resource filtering and recursive cases[].option cascading.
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

	// Global options apply before task pipeline_override and task options.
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
			for _, item := range sList {
				if item == target {
					return true
				}
			}
			return false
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

	// PI v2.8.0+ multi-key array: "hotkeys": [{"name": "KeymapInteract", "default": "F"}, ...]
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

	// Legacy single-key top-level "default" compatibility.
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

// ResolveHotkeyVK maps common key names to Win32 virtual key codes.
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
