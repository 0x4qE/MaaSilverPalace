package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// containsCJK 检查字符串是否包含汉字，用于拦截英文语系资源残留中文。
func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// isPipelineOCRNode 判断节点是否为扁平 OCR 或包含 OCR 子项的 And/Or 组合节点。
func isPipelineOCRNode(node map[string]any) bool {
	rec, ok := node["recognition"].(map[string]any)
	if !ok {
		return false
	}
	recType, _ := rec["type"].(string)
	if recType == "OCR" {
		return true
	}
	if recType == "And" || recType == "Or" {
		param, _ := rec["param"].(map[string]any)
		for _, key := range []string{"all_of", "any_of"} {
			items, _ := param[key].([]any)
			for _, raw := range items {
				sub, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if subRec, ok := sub["recognition"].(map[string]any); ok {
					if st, _ := subRec["type"].(string); st == "OCR" || st == "And" || st == "Or" {
						return true
					}
				}
			}
		}
	}
	return false
}

// recognitionSignature 生成识别结构签名，确保 en_us 覆盖层完整保留 And/Or 子项名、类型与 box_index。
func recognitionSignature(rec map[string]any) string {
	recType, _ := rec["type"].(string)
	if recType != "And" && recType != "Or" {
		return recType
	}
	param, _ := rec["param"].(map[string]any)
	key := "all_of"
	if recType == "Or" {
		key = "any_of"
	}
	items, _ := param[key].([]any)
	parts := make([]string, 0, len(items))
	for _, raw := range items {
		sub, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		subName, _ := sub["sub_name"].(string)
		subRec, _ := sub["recognition"].(map[string]any)
		parts = append(parts, subName+":"+recognitionSignature(subRec))
	}
	boxIdx, _ := json.Marshal(param["box_index"])
	return recType + "(" + string(boxIdx) + ")[" + strings.Join(parts, ",") + "]"
}

// collectOCRExpected 递归收集 OCR 节点及 And/Or 子项的 expected 正则。
func collectOCRExpected(rec map[string]any, out *[]string) {
	recType, _ := rec["type"].(string)
	param, _ := rec["param"].(map[string]any)
	switch recType {
	case "OCR":
		switch exp := param["expected"].(type) {
		case string:
			*out = append(*out, exp)
		case []any:
			for _, v := range exp {
				if s, ok := v.(string); ok {
					*out = append(*out, s)
				}
			}
		}
	case "And", "Or":
		for _, key := range []string{"all_of", "any_of"} {
			items, _ := param[key].([]any)
			for _, raw := range items {
				if sub, ok := raw.(map[string]any); ok {
					if subRec, ok := sub["recognition"].(map[string]any); ok {
						collectOCRExpected(subRec, out)
					}
				}
			}
		}
	}
}

// collectFocusTexts 递归收集 focus 字段中的全部展示文案。
func collectFocusTexts(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		*out = append(*out, x)
	case map[string]any:
		if content, ok := x["content"].(string); ok {
			*out = append(*out, content)
			return
		}
		for _, val := range x {
			collectFocusTexts(val, out)
		}
	}
}

// readJSONMap 读取 JSON 文件为 map[string]any。
func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 JSON 失败 %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("解析 JSON 失败 %s: %v", path, err)
	}
	return m
}

func TestI18nPipelineOverlayParity(t *testing.T) {
	root := resolveRepoRoot(t)
	baseDir := filepath.Join(root, "assets", "resource", "base", "pipeline")
	enDir := filepath.Join(root, "assets", "resource", "en_us", "pipeline")

	var ocrTotal, focusTotal int
	err := filepath.WalkDir(baseDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		rel, err := filepath.Rel(baseDir, path)
		if err != nil {
			return err
		}
		baseMap := readJSONMap(t, path)
		enPath := filepath.Join(enDir, rel)
		enMap := map[string]any{}
		if _, statErr := os.Stat(enPath); statErr == nil {
			enMap = readJSONMap(t, enPath)
		}

		// 校验英文覆盖层不包含多余节点或覆盖中文注释 desc。
		for k, v := range enMap {
			if _, ok := baseMap[k]; !ok {
				t.Errorf("en_us 存在 base 不存在的节点 %s:%s", rel, k)
				continue
			}
			if enNode, ok := v.(map[string]any); ok {
				if _, hasDesc := enNode["desc"]; hasDesc {
					t.Errorf("en_us 覆盖节点不应包含 desc（应继承 base 中文注释）: %s:%s", rel, k)
				}
				if _, hasDesc := enNode["_desc"]; hasDesc {
					t.Errorf("en_us 覆盖节点不应包含 _desc（应继承 base 中文注释）: %s:%s", rel, k)
				}
			}
		}

		for nodeName, rawBase := range baseMap {
			baseNode, ok := rawBase.(map[string]any)
			if !ok {
				continue
			}
			enNode, _ := enMap[nodeName].(map[string]any)

			if isPipelineOCRNode(baseNode) {
				ocrTotal++
				if enNode == nil {
					t.Errorf("缺失 en_us OCR 覆盖节点 %s:%s", rel, nodeName)
				} else {
					baseRec, _ := baseNode["recognition"].(map[string]any)
					enRec, ok := enNode["recognition"].(map[string]any)
					if !ok {
						t.Errorf("缺失 en_us recognition %s:%s", rel, nodeName)
					} else {
						if bs, es := recognitionSignature(baseRec), recognitionSignature(enRec); bs != es {
							t.Errorf("And/Or 识别结构不一致 %s:%s base=%s en=%s", rel, nodeName, bs, es)
						}
						var patterns []string
						collectOCRExpected(enRec, &patterns)
						for _, p := range patterns {
							if containsCJK(p) {
								t.Errorf("en_us OCR expected 残留中文 %s:%s -> %q", rel, nodeName, p)
							}
							if _, reErr := regexp.Compile(p); reErr != nil {
								t.Errorf("en_us OCR 正则非法 %s:%s -> %q: %v", rel, nodeName, p, reErr)
							}
						}
					}
				}
			}

			if rawBaseFocus, hasFocus := baseNode["focus"]; hasFocus {
				focusTotal++
				if enNode == nil {
					t.Errorf("缺失 en_us focus 覆盖节点 %s:%s", rel, nodeName)
					continue
				}
				rawEnFocus, hasEnFocus := enNode["focus"]
				if !hasEnFocus {
					t.Errorf("缺失 en_us focus 字段 %s:%s", rel, nodeName)
					continue
				}
				baseFocus, okB := rawBaseFocus.(map[string]any)
				enFocus, okE := rawEnFocus.(map[string]any)
				if !okB || !okE {
					t.Errorf("focus 字段格式不匹配 %s:%s", rel, nodeName)
					continue
				}
				if len(baseFocus) != len(enFocus) {
					t.Errorf("focus 键数量不一致 %s:%s base=%d en=%d", rel, nodeName, len(baseFocus), len(enFocus))
				}
				for fk, bv := range baseFocus {
					ev, exists := enFocus[fk]
					if !exists {
						t.Errorf("缺失 focus 键 %s:%s.%s", rel, nodeName, fk)
						continue
					}
					if reflect.TypeOf(bv) != reflect.TypeOf(ev) {
						t.Errorf("focus 值类型不一致 %s:%s.%s base=%T en=%T", rel, nodeName, fk, bv, ev)
					}
				}
				var texts []string
				collectFocusTexts(rawEnFocus, &texts)
				for _, txt := range texts {
					if containsCJK(txt) {
						t.Errorf("en_us focus 文案残留中文 %s:%s -> %q", rel, nodeName, txt)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ocrTotal == 0 || focusTotal == 0 {
		t.Fatalf("管线统计异常: ocr=%d focus=%d", ocrTotal, focusTotal)
	}
}

func TestI18nInterfaceAndDataParity(t *testing.T) {
	root := resolveRepoRoot(t)

	// 1. 界面多语系键集合一致且 en_us 不含中文。
	zhUI := readJSONMap(t, filepath.Join(root, "assets", "locales", "interface", "zh_cn.json"))
	enUI := readJSONMap(t, filepath.Join(root, "assets", "locales", "interface", "en_us.json"))
	for k := range zhUI {
		if _, ok := enUI[k]; !ok {
			t.Errorf("interface/en_us.json 缺少键 %s", k)
		}
	}
	for k, v := range enUI {
		if _, ok := zhUI[k]; !ok {
			t.Errorf("interface/en_us.json 存在多余键 %s", k)
		}
		if s, ok := v.(string); ok {
			if strings.TrimSpace(s) == "" {
				t.Errorf("interface/en_us.json 键为空 %s", k)
			}
			if containsCJK(s) {
				t.Errorf("interface/en_us.json 残留中文 %s: %q", k, s)
			}
		}
	}

	// 2. data/locales/terms.json 词库与提示文案须同时具备非空 zh_cn 与 en_us。
	termsDoc := readJSONMap(t, filepath.Join(root, "data", "locales", "terms.json"))
	if terms, ok := termsDoc["terms"].(map[string]any); ok {
		for key, raw := range terms {
			m, ok := raw.(map[string]any)
			if !ok {
				t.Errorf("terms.%s 不是对象", key)
				continue
			}
			for _, loc := range []string{"zh_cn", "en_us"} {
				arr, _ := m[loc].([]any)
				if len(arr) == 0 {
					t.Errorf("terms.%s 缺少非空 %s", key, loc)
				}
			}
		}
	} else {
		t.Fatal("data/locales/terms.json 缺少 terms 字段")
	}
	if msgs, ok := termsDoc["messages"].(map[string]any); ok {
		for key, raw := range msgs {
			m, ok := raw.(map[string]any)
			if !ok {
				t.Errorf("messages.%s 不是对象", key)
				continue
			}
			for _, loc := range []string{"zh_cn", "en_us"} {
				s, _ := m[loc].(string)
				if strings.TrimSpace(s) == "" {
					t.Errorf("messages.%s 缺少非空 %s", key, loc)
				}
			}
			if en, _ := m["en_us"].(string); containsCJK(en) {
				t.Errorf("messages.%s.en_us 残留中文: %q", key, en)
			}
		}
	} else {
		t.Fatal("data/locales/terms.json 缺少 messages 字段")
	}

	// 3. 7 份升级后的布局 JSON 的 ocr_keywords 及 tradeport 白名单分类词表。
	layoutPaths := []string{
		"data/bounties/layout.json",
		"data/gifting/layout.json",
		"data/hilbert/layout.json",
		"data/milestones/layout.json",
		"data/newspaper/layout.json",
		"data/tradeport/layout.json",
		"data/combat/meta_and_categories.json",
	}
	for _, rel := range layoutPaths {
		doc := readJSONMap(t, filepath.Join(root, filepath.FromSlash(rel)))
		if kwMap, ok := doc["ocr_keywords"].(map[string]any); ok {
			for k, raw := range kwMap {
				byLoc, ok := raw.(map[string]any)
				if !ok {
					t.Errorf("%s ocr_keywords.%s 应为多语系对象", rel, k)
					continue
				}
				for _, loc := range []string{"zh_cn", "en_us"} {
					arr, _ := byLoc[loc].([]any)
					if len(arr) == 0 {
						t.Errorf("%s ocr_keywords.%s 缺少非空 %s", rel, k, loc)
					}
				}
			}
		}
		if rel == "data/tradeport/layout.json" {
			cats, _ := doc["whitelist_categories"].(map[string]any)
			for cat, rawCat := range cats {
				cm, _ := rawCat.(map[string]any)
				byLoc, ok := cm["keywords"].(map[string]any)
				if !ok {
					t.Errorf("%s whitelist_categories.%s.keywords 应为多语系对象", rel, cat)
					continue
				}
				for _, loc := range []string{"zh_cn", "en_us"} {
					arr, _ := byLoc[loc].([]any)
					if len(arr) == 0 {
						t.Errorf("%s whitelist_categories.%s.keywords 缺少非空 %s", rel, cat, loc)
					}
				}
			}
		}
	}

	// 4. 全部历练副本与角色资料具备非空 zh_cn / en_us 名称。
	stageFiles, err := filepath.Glob(filepath.Join(root, "data", "combat", "stages", "*.json"))
	if err != nil || len(stageFiles) == 0 {
		t.Fatalf("未找到历练副本数据文件: %v", err)
	}
	for _, sf := range stageFiles {
		doc := readJSONMap(t, sf)
		stages, _ := doc["stages"].([]any)
		for _, raw := range stages {
			s, _ := raw.(map[string]any)
			id, _ := s["id"].(string)
			names, _ := s["names"].(map[string]any)
			for _, loc := range []string{"zh_cn", "en_us"} {
				v, _ := names[loc].(string)
				if strings.TrimSpace(v) == "" {
					t.Errorf("%s stage %s 缺少 names.%s", filepath.Base(sf), id, loc)
				}
			}
		}
	}
	charDoc := readJSONMap(t, filepath.Join(root, "data", "characters", "profiles.json"))
	chars, _ := charDoc["characters"].([]any)
	for _, raw := range chars {
		ch, _ := raw.(map[string]any)
		id, _ := ch["id"].(string)
		names, _ := ch["names"].(map[string]any)
		for _, loc := range []string{"zh_cn", "en_us"} {
			v, _ := names[loc].(string)
			if strings.TrimSpace(v) == "" {
				t.Errorf("profiles.json 角色 %s 缺少 names.%s", id, loc)
			}
		}
	}

	// 5. Ariadne 拓扑与 c3 布局 JSON 语法完整性校验。
	ariadneFiles := []string{
		filepath.Join(root, "internal", "ariadne", "settings_layout.json"),
		filepath.Join(root, "internal", "ariadne", "approach_terms.json"),
		filepath.Join(root, "internal", "c3", "c3_layout.json"),
	}
	topoFiles, _ := filepath.Glob(filepath.Join(root, "internal", "ariadne", "topology", "*.json"))
	ariadneFiles = append(ariadneFiles, topoFiles...)
	for _, af := range ariadneFiles {
		_ = readJSONMap(t, af)
	}
}

func TestI18nLocaleMessageFallback(t *testing.T) {
	zh := platform.LocaleMessage(contract.LocaleZHCN, "coffeehouse.session_summary", 2, 120, 60)
	if !strings.Contains(zh, "咖啡工坊完成 2 局") {
		t.Fatalf("zh_cn 格式化结果异常: %q", zh)
	}
	en := platform.LocaleMessage(contract.LocaleENUS, "coffeehouse.session_summary", 2, 120, 60)
	if !strings.Contains(en, "Coffeehouse completed 2 run(s)") || containsCJK(en) {
		t.Fatalf("en_us 格式化结果异常: %q", en)
	}
	// 未配置语系（如 ja_jp）应回退至 en_us，而非输出中文或裸键。
	fallback := platform.LocaleMessage(contract.LocaleCode("ja_jp"), "window.minimized")
	if fallback != platform.LocaleMessage(contract.LocaleENUS, "window.minimized") {
		t.Fatalf("ja_jp 回退链异常: got=%q", fallback)
	}
}

func TestI18nMaaResourceENUSMerge(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过 C++ MaaFramework 6.0 资源合并验证（去掉 -short 或使用 verify_repo.py --final 运行）")
	}
	root := resolveRepoRoot(t)
	ensureMaaBinaryEnv(t, root)
	userDir := sharedLogUserDir
	if userDir == "" {
		userDir = t.TempDir()
	}
	rt, err := host.NewRuntime(root, userDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.InitMaa(); err != nil {
		t.Fatal(err)
	}
	res, err := maa.NewResource()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Destroy() }()
	_ = res.UseCPU()
	if err := rt.BindResource(res); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{
		filepath.Join(root, "assets", "resource", "base"),
		filepath.Join(root, "assets", "resource", "en_us"),
	} {
		job, bErr := res.PostBundle(b)
		if bErr != nil || !job.Wait().Success() {
			t.Fatalf("PostBundle(%s) 失败: %v", b, bErr)
		}
	}

	checks := map[string][]string{
		"Scene_AnyEnterWorld":                      {"Function\\\\s*Wheel", "[1120,665,155,45]"},
		"PublishNewspaper_BoardReady":              {"(?i)Publish", "[40,15,140,50]"},
		"CombatStamina_CatDailyPrep":               {"Daily\\\\s*Routine", "[180,260,150,55]"},
		"Scene_RedlineGuard":                       {"Curated\\\\s*Bundles", "Revelation", "[20,15,220,340]"},
		"CombatStamina_RefillGuard":                {"Replenish\\\\s*Vitality", "Cancel"},
		"ClaimMilestones_ExplorationOverviewReady": {"City\\\\s*Exploration", "Morgue\\\\s*Street"},
		"RunBounties_RecordsReady":                 {"Bounty\\\\s*Registry", "Civic\\\\s*Commissions\\\\s*Board"},
	}
	for node, wants := range checks {
		nodeJSON, err := res.GetNodeJSON(node)
		if err != nil {
			t.Fatalf("GetNodeJSON(%s) 失败: %v", node, err)
		}
		for _, w := range wants {
			if !strings.Contains(nodeJSON, w) {
				t.Errorf("节点 %s 合并结果缺少 %q: %s", node, w, nodeJSON)
			}
		}
	}
}
