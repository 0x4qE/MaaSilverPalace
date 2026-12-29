package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripJSONCAndResolveCascadingHotkeys(t *testing.T) {
	jsonc := []byte(`{
		// single-line comment with "quoted" text
		"url": "https://example.com//not-a-comment/*keep*/",
		/* multi-line
		   comment */
		"arr": [1, 2, 3,],
		"nested": {
			"key": "val",
		},
	}`)
	clean := StripJSONC(jsonc)
	var parsed map[string]any
	if err := json.Unmarshal(clean, &parsed); err != nil {
		t.Fatalf("StripJSONC produced invalid JSON: %v\nclean=%s", err, string(clean))
	}
	if parsed["url"] != "https://example.com//not-a-comment/*keep*/" {
		t.Fatalf("StripJSONC corrupted URL string: %v", parsed["url"])
	}

	// Build a temporary PI project with JSONC fragments, global_option, controller/resource filter,
	// cascading cases[].option, input pipeline_type coercion, and hotkey VK substitution.
	dir := t.TempDir()
	rootJSON := `{
		"interface_version": 2,
		"import": ["tasks/demo.json",],
		"global_option": ["Global_Mode",],
		"option": {
			"Global_Mode": {
				"type": "select",
				"default_case": "normal",
				"cases": [
					{
						"name": "normal",
						"pipeline_override": {
							"DemoEntry": { "attach": { "global_flag": true, "mode": "global" } }
						}
					}
				]
			}
		}
	}`
	fragJSON := `{
		// fragment with JSONC
		"task": [
			{
				"name": "DemoTask",
				"entry": "DemoEntry",
				"controller": ["Win32-Foreground"],
				"option": ["Opt_CtrlOnly", "Opt_Cascade", "Opt_Input", "Opt_Hotkey", "Opt_ResFiltered"],
				"pipeline_override": {
					"DemoEntry": { "attach": { "mode": "task" } }
				}
			}
		],
		"option": {
			"Opt_CtrlOnly": {
				"type": "select",
				"controller": ["Win32-Foreground"],
				"default_case": "on",
				"cases": [
					{
						"name": "on",
						"option": ["Opt_CtrlChild"],
						"pipeline_override": { "DemoEntry": { "attach": { "ctrl_only": true } } }
					}
				]
			},
			"Opt_CtrlChild": {
				"type": "select",
				"default_case": "yes",
				"cases": [
					{
						"name": "yes",
						"pipeline_override": { "DemoEntry": { "attach": { "ctrl_child": true } } }
					}
				]
			},
			"Opt_ResFiltered": {
				"type": "select",
				"resource": ["Global-EN"],
				"default_case": "en",
				"cases": [
					{
						"name": "en",
						"pipeline_override": { "DemoEntry": { "attach": { "en_only": true } } }
					}
				]
			},
			"Opt_Cascade": {
				"type": "switch",
				"default_case": "custom",
				"cases": [
					{
						"name": "custom",
						"option": ["Opt_Leaf"],
						"pipeline_override": { "DemoEntry": { "attach": { "cascaded": true } } }
					}
				]
			},
			"Opt_Leaf": {
				"type": "checkbox",
				"default_case": ["a"],
				"cases": [
					{
						"name": "a",
						"pipeline_override": { "DemoEntry": { "attach": { "leaf_a": true } } }
					}
				]
			},
			"Opt_Input": {
				"type": "input",
				"inputs": [
					{ "name": "runs", "pipeline_type": "int", "default": "3" },
					{ "name": "dry", "pipeline_type": "bool", "default": "true" },
					{ "name": "label", "pipeline_type": "string", "default": "hi" }
				],
				"pipeline_override": {
					"DemoEntry": {
						"attach": {
							"runs": "{runs}",
							"dry": "{dry}",
							"label": "{label}"
						}
					}
				}
			},
			"Opt_Hotkey": {
				"type": "hotkey",
				"default": "F",
				"pipeline_override": {
					"DemoEntry": {
						"attach": {
							"interact_vk": "{Opt_Hotkey}",
							"primary_vk": "{Opt_Hotkey.primary}"
						}
					}
				}
			}
		}
	}`
	if err := os.MkdirAll(filepath.Join(dir, "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	ifacePath := filepath.Join(dir, "interface.json")
	if err := os.WriteFile(ifacePath, []byte(rootJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks", "demo.json"), []byte(fragJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := LoadProject(ifacePath)
	if err != nil {
		t.Fatalf("LoadProject failed: %v", err)
	}

	// Verify hotkey mappings requested by spec.
	for name, want := range map[string]int{"F": 70, "W": 87, "Space": 32, "1": 49, "F1": 112} {
		got, ok := ResolveHotkeyVK(name)
		if !ok || got != want {
			t.Fatalf("ResolveHotkeyVK(%q) = (%d, %v), want (%d, true)", name, got, ok, want)
		}
	}

	// 1. Matching controller ("Win32-Foreground") and non-matching resource ("CN").
	entry, okCtrl, overrides, err := doc.ResolveTask("DemoTask", "Win32-Foreground", "CN", map[string]any{
		"Opt_Input":  map[string]any{"runs": "5", "dry": "true", "label": "ok"},
		"Opt_Hotkey": "Space",
	})
	if err != nil {
		t.Fatalf("ResolveTask failed: %v", err)
	}
	if entry != "DemoEntry" || !okCtrl {
		t.Fatalf("entry=%q okCtrl=%v, want DemoEntry/true", entry, okCtrl)
	}
	attach := overrides["DemoEntry"].(map[string]any)["attach"].(map[string]any)
	if attach["global_flag"] != true || attach["mode"] != "task" {
		t.Fatalf("global_option/task override precedence wrong: %+v", attach)
	}
	if attach["ctrl_only"] != true || attach["ctrl_child"] != true {
		t.Fatalf("controller option/child should apply: %+v", attach)
	}
	if _, leaked := attach["en_only"]; leaked {
		t.Fatalf("resource-filtered option should be skipped for CN: %+v", attach)
	}
	if attach["cascaded"] != true || attach["leaf_a"] != true {
		t.Fatalf("cascading options missing: %+v", attach)
	}
	if attach["runs"] != 5 || attach["dry"] != true || attach["label"] != "ok" {
		t.Fatalf("input coercion mismatch: %+v", attach)
	}
	if attach["interact_vk"] != 32 || attach["primary_vk"] != 32 {
		t.Fatalf("hotkey VK substitution mismatch: %+v", attach)
	}

	// 2. Non-matching controller ("Win32-Background") skips Opt_CtrlOnly and Opt_CtrlChild.
	_, okCtrl2, overrides2, err := doc.ResolveTask("DemoTask", "Win32-Background", "Global-EN", nil)
	if err != nil {
		t.Fatalf("ResolveTask(bg) failed: %v", err)
	}
	if okCtrl2 {
		t.Fatalf("expected supportsController=false for Win32-Background")
	}
	attach2 := overrides2["DemoEntry"].(map[string]any)["attach"].(map[string]any)
	if _, leaked := attach2["ctrl_only"]; leaked {
		t.Fatalf("ctrl_only should be skipped on Win32-Background: %+v", attach2)
	}
	if _, leaked := attach2["ctrl_child"]; leaked {
		t.Fatalf("ctrl_child should be skipped when parent option skipped: %+v", attach2)
	}
	if attach2["en_only"] != true {
		t.Fatalf("en_only should apply for Global-EN resource: %+v", attach2)
	}
	if attach2["interact_vk"] != 70 || attach2["primary_vk"] != 70 {
		t.Fatalf("default hotkey F (70) not applied: %+v", attach2)
	}
}

func TestLoadRepoInterfaceJSON(t *testing.T) {
	ifacePath := filepath.Clean(filepath.Join("..", "..", "assets", "interface.json"))
	doc, err := LoadProject(ifacePath)
	if err != nil {
		t.Fatalf("LoadProject(assets/interface.json) failed: %v", err)
	}
	if len(doc.Task) == 0 {
		t.Fatal("expected merged tasks from assets/interface.json")
	}
	entry, okCtrl, overrides, err := doc.ResolveTask("Coffeehouse", "Win32-Front", "CN", map[string]any{
		"Coffee_Runs": "spend_remaining",
	})
	if err != nil || entry != "Coffeehouse_Start" || !okCtrl {
		t.Fatalf("ResolveTask(Coffeehouse) failed: entry=%q okCtrl=%v err=%v", entry, okCtrl, err)
	}
	attach := overrides["Coffeehouse_PlayMatch"].(map[string]any)["attach"].(map[string]any)
	if attach["spend_remaining"] != true {
		t.Fatal("expected spend_remaining=true override on Coffeehouse_PlayMatch")
	}
	if attach["free_time_refill"] != "none" {
		t.Fatalf("expected free_time_refill=none under spend_remaining, got %v", attach["free_time_refill"])
	}
}

func TestResolveRepoKeymapHotkeys(t *testing.T) {
	ifacePath := filepath.Clean(filepath.Join("..", "..", "assets", "interface.json"))
	doc, err := LoadProject(ifacePath)
	if err != nil {
		t.Fatalf("LoadProject(assets/interface.json) failed: %v", err)
	}

	wantDefaults := map[string]int{
		"__AutoFightActionInteract": 70, // F
		"__NavActionInteract":       70, // F
		"__NavActionMount":          86, // V
		"__NavActionMap":            77, // M
		"__AutoFightActionSkill":    69, // E
		"__AutoFightActionUlt":      81, // Q
		"__AutoFightActionDodge":    16, // Shift
		"__AutoFightActionSwitch1":  49, // 1
		"__AutoFightActionSwitch2":  50, // 2
		"__AutoFightActionSwitch3":  51, // 3
		"__AutoFightActionSwitch4":  52, // 4
		"__NavActionMoveForward":    87, // W
		"__NavActionMoveBackward":   83, // S
		"__NavActionMoveLeft":       65, // A
		"__NavActionMoveRight":      68, // D
		"__NavActionSprint":         16, // Shift
		"__NavActionJump":           32, // Space
	}

	_, _, overrides, err := doc.ResolveTask("CombatStamina", "Win32-Front", "CN", nil)
	if err != nil {
		t.Fatalf("ResolveTask(CombatStamina) failed: %v", err)
	}
	raw, err := json.Marshal(overrides)
	if err != nil {
		t.Fatalf("json.Marshal(overrides) failed: %v", err)
	}
	if strings.Contains(string(raw), "{Keymap") {
		t.Fatalf("resolved overrides still contain unsubstituted Keymap placeholder: %s", string(raw))
	}
	for node, wantVK := range wantDefaults {
		patch, ok := overrides[node].(map[string]any)
		if !ok {
			t.Fatalf("missing hotkey override for %s", node)
		}
		gotVK, ok := patch["key"].(int)
		if !ok || gotVK != wantVK {
			t.Fatalf("hotkey override %s.key = %#v (%T), want %d", node, patch["key"], patch["key"], wantVK)
		}
	}

	// Verify user overrides via nested option map (PI v2 format) and flat fallback.
	_, _, customOverrides, err := doc.ResolveTask("CombatStamina", "Win32-Front", "CN", map[string]any{
		"KeymapGeneral": map[string]any{"KeymapInteract": "G"},
		"KeymapFight":   map[string]any{"KeymapSkill": "R", "KeymapDodge": "Alt+C"},
		"KeymapMove":    map[string]string{"KeymapJump": "F1"},
		"KeymapUlt":     "T",
	})
	if err != nil {
		t.Fatalf("ResolveTask(custom keymap) failed: %v", err)
	}
	customRaw, err := json.Marshal(customOverrides)
	if err != nil {
		t.Fatalf("json.Marshal(customOverrides) failed: %v", err)
	}
	if strings.Contains(string(customRaw), "{Keymap") {
		t.Fatalf("custom overrides still contain unsubstituted Keymap placeholder: %s", string(customRaw))
	}
	wantCustom := map[string]int{
		"__AutoFightActionInteract": 71,  // G
		"__NavActionInteract":       71,  // G
		"__AutoFightActionSkill":    82,  // R
		"__AutoFightActionDodge":    67,  // C (primary of Alt+C)
		"__AutoFightActionUlt":      84,  // T (flat fallback)
		"__NavActionJump":           112, // F1
		"__NavActionMoveForward":    87,  // W (default preserved)
	}
	for node, wantVK := range wantCustom {
		patch := customOverrides[node].(map[string]any)
		gotVK, ok := patch["key"].(int)
		if !ok || gotVK != wantVK {
			t.Fatalf("custom hotkey override %s.key = %#v (%T), want %d", node, patch["key"], patch["key"], wantVK)
		}
	}

	// Invalid key name must fail closed.
	if _, _, _, err := doc.ResolveTask("CombatStamina", "Win32-Front", "CN", map[string]any{
		"KeymapFight": map[string]any{"KeymapSkill": "NOT_A_KEY"},
	}); err == nil {
		t.Fatal("expected invalid hotkey choice to return error")
	}
}

func TestDailyRoutinePresetCoffeehouseRefillGuard(t *testing.T) {
	ifacePath := filepath.Clean(filepath.Join("..", "..", "assets", "interface.json"))
	doc, err := LoadProject(ifacePath)
	if err != nil {
		t.Fatalf("LoadProject(assets/interface.json) failed: %v", err)
	}
	var coffeeChoices map[string]any
	for _, preset := range doc.Preset {
		if preset["name"] != "DailyRoutine" {
			continue
		}
		tasks, _ := preset["task"].([]any)
		for _, rawTask := range tasks {
			tk, _ := rawTask.(map[string]any)
			if tk["name"] == "Coffeehouse" {
				coffeeChoices, _ = tk["option"].(map[string]any)
				break
			}
		}
	}
	if coffeeChoices == nil {
		t.Fatal("DailyRoutine preset missing Coffeehouse task options")
	}
	if coffeeChoices["Coffee_FreeTimeRefill"] != "No" {
		t.Fatalf("DailyRoutine Coffee_FreeTimeRefill = %v, want \"No\"", coffeeChoices["Coffee_FreeTimeRefill"])
	}
	_, _, overrides, err := doc.ResolveTask("Coffeehouse", "Win32-Front", "CN", coffeeChoices)
	if err != nil {
		t.Fatalf("ResolveTask(DailyRoutine Coffeehouse) failed: %v", err)
	}
	attach := overrides["Coffeehouse_PlayMatch"].(map[string]any)["attach"].(map[string]any)
	if attach["spend_remaining"] != true || attach["free_time_refill"] != "none" {
		t.Fatalf("DailyRoutine Coffeehouse attach mismatch: %+v", attach)
	}
	if overrides["Coffeehouse_RefillGuard"].(map[string]any)["enabled"] != true {
		t.Fatalf("expected Coffeehouse_RefillGuard enabled=true, got %+v", overrides["Coffeehouse_RefillGuard"])
	}
	if overrides["Coffeehouse_RefillUseItem"].(map[string]any)["enabled"] != false {
		t.Fatalf("expected Coffeehouse_RefillUseItem enabled=false, got %+v", overrides["Coffeehouse_RefillUseItem"])
	}

	// Verify SG_ReorderInformants is fully removed from options and Minigames preset.
	if _, exists := doc.Option["SG_ReorderInformants"]; exists {
		t.Fatal("SG_ReorderInformants option should have been removed")
	}
	for _, preset := range doc.Preset {
		if preset["name"] != "Minigames" {
			continue
		}
		tasks, _ := preset["task"].([]any)
		for _, rawTask := range tasks {
			tk, _ := rawTask.(map[string]any)
			if tk["name"] == "ScarletGambit" {
				opts, _ := tk["option"].(map[string]any)
				if _, exists := opts["SG_ReorderInformants"]; exists {
					t.Fatal("Minigames preset ScarletGambit should not reference SG_ReorderInformants")
				}
				if _, _, sgOverrides, err := doc.ResolveTask("ScarletGambit", "Win32-Front", "CN", opts); err != nil {
					t.Fatalf("ResolveTask(Minigames ScarletGambit) failed: %v", err)
				} else if raw, _ := json.Marshal(sgOverrides); strings.Contains(string(raw), "{Keymap") {
					t.Fatalf("Minigames ScarletGambit overrides still contain Keymap placeholder: %s", string(raw))
				}
			}
		}
	}
}
