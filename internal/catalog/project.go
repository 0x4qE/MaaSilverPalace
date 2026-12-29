package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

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

// MapSlice 兼容单个 JSON 对象 `{...}` 或对象数组 `[{...}]` 的反序列化，
// 对齐 ProjectInterface V2 `interface_import.schema.json` 规范。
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

// OrderedDoc 保持 PI v2 interface.json 顶层字段的确定性输出顺序。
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

// StripJSONC 去除 JSON 字符串外部的 // 单行注释、/* */ 块注释及尾随逗号。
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

	// 第二遍扫描：去除紧邻 '}' 或 ']' 之前的尾随逗号。
	out := make([]byte, 0, len(noComments))
	inStr = false
	escaped = false
	m := len(noComments)
	for i := range m {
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

// LoadProject 加载支持 JSONC 的 interface.json 并按 import 顺序合并全部片段文件。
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
		maps.Copy(doc.Option, fragment.Option)
	}
	return doc, nil
}
