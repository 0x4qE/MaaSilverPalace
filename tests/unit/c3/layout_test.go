package c3_test

import (
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func TestResolveLayoutConfigKeymapOverrides(t *testing.T) {
	base := c3.DefaultLayout()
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
	lay := c3.DefaultLayout()
	c3.ApplyKeymapOverrides(&lay.Keymap, cfg.Input.Keymap)
	if lay.Keymap.Skill != 'G' || lay.Keymap.Interact != 'R' || lay.Keymap.Dodge != 'V' ||
		lay.Keymap.Party[0] != platform.VKF1 || lay.Keymap.Map != 'M' || lay.Keymap.Esc != platform.VKEscape {
		t.Fatalf("热键覆写解析结果异常: %+v", lay.Keymap)
	}

	// 验证 DefaultLayout 单例未被任何覆写污染。
	after := c3.DefaultLayout()
	if after.Keymap.Skill != origSkill || after.Keymap.Interact != origInteract || after.Keymap.Party[0] != origParty1 {
		t.Fatalf("DefaultLayout 单例被篡改: before=(%d,%d,%d) after=(%d,%d,%d)",
			origSkill, origInteract, origParty1,
			after.Keymap.Skill, after.Keymap.Interact, after.Keymap.Party[0])
	}
}
