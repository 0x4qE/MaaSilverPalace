package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

func TestPureGoDefaults(t *testing.T) {
	loaded, err := Load(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("Load(empty dirs) failed: %v", err)
	}
	def := Default()
	if !reflect.DeepEqual(loaded, def) {
		t.Fatalf("Load(empty dirs) drifted from Default():\nloaded=%+v\ndefault=%+v", loaded, def)
	}
	if ch, ok := def.ChannelByID("bilibili_cn"); !ok || !ch.HasBilibiliSDK {
		t.Fatalf("expected bilibili_cn channel with HasBilibiliSDK=true, got %+v (ok=%v)", ch, ok)
	}
	gCh, ok := def.ChannelByID("global")
	if !ok {
		t.Fatal("expected global channel in Default()")
	}
	reGlobal, err := regexp.Compile(gCh.LauncherTitleRegex)
	if err != nil {
		t.Fatalf("invalid global LauncherTitleRegex %q: %v", gCh.LauncherTitleRegex, err)
	}
	for _, want := range []string{"白银之城", "白银之城Global", "Silver Palace", "SilverPalaceGlobal"} {
		if !reGlobal.MatchString(want) {
			t.Fatalf("global LauncherTitleRegex %q failed to match %q", gCh.LauncherTitleRegex, want)
		}
	}
}

func TestUserDataLocalTOMLOverrideAndInvalidTOMLRejection(t *testing.T) {
	installDir := t.TempDir()
	userDir := t.TempDir()
	localTOML := filepath.Join(userDir, "local.toml")
	overrideBody := `[safety]
default_min_stamina_reserve = 120

[diag]
backup_count = 7

[input.keymap]
interact = "E"
map = "M"
`
	if err := os.WriteFile(localTOML, []byte(overrideBody), 0o644); err != nil {
		t.Fatal(err)
	}

	merged, err := Load(installDir, userDir)
	if err != nil {
		t.Fatalf("Load with local.toml override failed: %v", err)
	}
	if merged.Safety.DefaultMinStaminaReserve != 120 {
		t.Fatalf("Safety.DefaultMinStaminaReserve = %d, want 120", merged.Safety.DefaultMinStaminaReserve)
	}
	if merged.Diag.BackupCount != 7 {
		t.Fatalf("Diag.BackupCount = %d, want 7", merged.Diag.BackupCount)
	}
	if merged.Input.Keymap["interact"] != "E" || merged.Input.Keymap["map"] != "M" {
		t.Fatalf("Input.Keymap override lost: %+v", merged.Input.Keymap)
	}
	if merged.Viewport.ReferenceWidth != 1280 || merged.Viewport.ReferenceHeight != 720 {
		t.Fatalf("Viewport base fields were lost during partial override: %+v", merged.Viewport)
	}

	if err := os.WriteFile(localTOML, []byte("not = [valid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(installDir, userDir); err == nil {
		t.Fatal("expected invalid local.toml override to fail closed")
	}
}
