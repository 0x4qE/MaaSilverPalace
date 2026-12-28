package c3

import (
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func TestResolveLayoutConfigKeymapOverrides(t *testing.T) {
	base := DefaultLayout()
	origSkill := base.Keymap.Skill
	origInteract := base.Keymap.Interact
	origParty1 := base.Keymap.Party[0]

	cfg := config.Default()
	cfg.Input.Keymap = map[string]string{
		"skill":    "G",
		"interact": "82", // 'R'
		"dodge":    "V",
		"party1":   "F1",
		"map":      "M",
		"esc":      "ESC",
	}
	sess, err := platform.NewDirectSession(nil, nil, cfg, platform.Paths{}, nil)
	if sess == nil && err != nil {
		// NewDirectSession requires non-nil controller; construct a config-only layout check directly.
		lay := DefaultLayout()
		for k, v := range cfg.Input.Keymap {
			if vk, ok := parseKeyOverrideVK(v); ok {
				applyKeymapOverride(&lay.Keymap, k, vk)
			}
		}
		if lay.Keymap.Skill != 'G' || lay.Keymap.Interact != 'R' || lay.Keymap.Dodge != 'V' ||
			lay.Keymap.Party[0] != platform.VKF1 || lay.Keymap.Map != 'M' || lay.Keymap.Esc != platform.VKEscape {
			t.Fatalf("unexpected resolved keymap: %+v", lay.Keymap)
		}
	}

	// Ensure DefaultLayout singleton was never mutated.
	after := DefaultLayout()
	if after.Keymap.Skill != origSkill || after.Keymap.Interact != origInteract || after.Keymap.Party[0] != origParty1 {
		t.Fatalf("DefaultLayout mutated: before=(%d,%d,%d) after=(%d,%d,%d)",
			origSkill, origInteract, origParty1,
			after.Keymap.Skill, after.Keymap.Interact, after.Keymap.Party[0])
	}
}
