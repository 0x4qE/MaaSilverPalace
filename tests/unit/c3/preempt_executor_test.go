package c3_test

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
)

func TestSingleConsumerArbiter_Merges210msWindowNoDoubleParry(t *testing.T) {
	arb := c3.NewSingleConsumerArbiter(210 * time.Millisecond)
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	batch := []c3.WarningEvent{
		{Source: c3.WarningSourceQTEPrompt, Timestamp: t0},
		{Source: c3.WarningSourceRadarFlash, Timestamp: t0.Add(10 * time.Millisecond)},
		{Source: c3.WarningSourceSilverCueYellow, Timestamp: t0.Add(20 * time.Millisecond)},
	}
	ev, ok := arb.ConsumeBatch(batch)
	if !ok {
		t.Fatal("首批合并预警应当被消费")
	}
	if ev.Priority != c3.PriorityParry || ev.Action != "parry" {
		t.Fatalf("期望化解（97），实际 priority=%d action=%q", ev.Priority, ev.Action)
	}

	// 210ms 合并窗口内的重复弹反/闪避预警必须丢弃，防止连按两次打断防反窗口。
	for _, offset := range []time.Duration{40 * time.Millisecond, 120 * time.Millisecond, 200 * time.Millisecond} {
		if _, dupOK := arb.Consume(c3.WarningEvent{
			Source:    c3.WarningSourceSilverCueYellow,
			Timestamp: t0.Add(20*time.Millisecond + offset),
		}); dupOK {
			t.Fatalf("+%v 处的重复预警本应在 210ms 窗口内被抑制", offset)
		}
	}

	// 超过 210ms 合并窗口后，新的预警应当正常接收。
	if ev2, ok2 := arb.Consume(c3.WarningEvent{
		Source:    c3.WarningSourceSilverCueRed,
		Timestamp: t0.Add(250 * time.Millisecond),
	}); !ok2 || ev2.Priority != c3.PriorityDodge {
		t.Fatalf("窗口过期后期望接收闪避（96），实际 ok=%v priority=%d", ok2, ev2.Priority)
	}

	consumed, dropped := arb.Stats()
	if consumed != 2 || dropped != 3 {
		t.Fatalf("仲裁统计异常: consumed=%d dropped=%d（期望 2, 3）", consumed, dropped)
	}
}

func TestExitGuard_WeeklyBossStateSeparationAnd5sThrottle(t *testing.T) {
	guard := c3.NewExitGuard(c3.DefaultExitGuardConfig())
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	ocrCalls := 0
	noBanner := func(_ *image.RGBA, _ bool) (c3.PauseExitKind, string) {
		ocrCalls++
		return c3.ExitNone, ""
	}

	// 战斗 HUD 活跃期间在 t0 跑一次 OCR，随后 5 秒内节流跳过。
	for i := range 10 {
		dec := guard.Evaluate(t0.Add(time.Duration(i*200)*time.Millisecond), true, false, nil, noBanner)
		if dec.Kind != c3.ExitNone {
			t.Fatalf("tick %d: 期望 ExitNone，实际 %s", i, dec.Kind)
		}
	}
	if ocrCalls != 1 {
		t.Fatalf("2 秒活跃 HUD 期间期望节流为 1 次 OCR，实际 %d 次", ocrCalls)
	}

	// 超过 5 秒后放行一次兜底 OCR。
	dec5s := guard.Evaluate(t0.Add(5100*time.Millisecond), true, false, nil, noBanner)
	if !dec5s.RanOCR || ocrCalls != 2 {
		t.Fatalf("5.1s 时应放行兜底 OCR: ranOCR=%v calls=%d", dec5s.RanOCR, ocrCalls)
	}

	// 连续 2 帧短暂 HUD 闪烁绝不按 ESC，也不跑 OCR。
	f1 := guard.Evaluate(t0.Add(5200*time.Millisecond), false, false, nil, noBanner)
	f2 := guard.Evaluate(t0.Add(5240*time.Millisecond), false, false, nil, noBanner)
	if f1.ShouldPressESC || f2.ShouldPressESC || f1.RanOCR || f2.RanOCR {
		t.Fatalf("2 帧闪烁保护期间不得触发 ESC 或 OCR: f1=%+v f2=%+v", f1, f2)
	}

	// 第 3 帧无 HUD 进入过场等待态（<=12s 且无横幅）：暂停锁定时钟，不按 ESC。
	f3 := guard.Evaluate(t0.Add(6000*time.Millisecond), false, false, nil, noBanner)
	if f3.Kind != c3.ExitCutsceneWait || !f3.PauseLockTimer || f3.ShouldPressESC {
		t.Fatalf("期望进入不按 ESC 的 ExitCutsceneWait，实际: %+v", f3)
	}

	// 周本胜利横幅正常结束战斗。
	winCheck := func(_ *image.RGBA, _ bool) (c3.PauseExitKind, string) {
		return c3.ExitVictory, "Arena_BossCompleteBanner"
	}
	win := guard.Evaluate(t0.Add(7000*time.Millisecond), false, false, nil, winCheck)
	if win.Kind != c3.ExitVictory || win.Node != "Arena_BossCompleteBanner" {
		t.Fatalf("期望命中 Arena_BossCompleteBanner 胜利退场，实际: %+v", win)
	}

	// 战斗仍活跃时到达硬截止时间必须如实返回超时。
	guard.Reset()
	timeout := guard.Evaluate(t0.Add(60*time.Second), true, true, nil, noBanner)
	if timeout.Kind != c3.ExitTimeout {
		t.Fatalf("HUD 活跃且超时应返回 ExitTimeout，实际: %+v", timeout)
	}
}

func TestExitGuard_CutsceneOCRThrottledAt450ms(t *testing.T) {
	cfg := c3.DefaultExitGuardConfig()
	if cfg.CutsceneOCRInterval != 450*time.Millisecond {
		t.Fatalf("DefaultExitGuardConfig().CutsceneOCRInterval = %v，期望 450ms", cfg.CutsceneOCRInterval)
	}
	guard := c3.NewExitGuard(cfg)
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	guard.ArmActiveAt(t0)

	ocrCalls := 0
	noBanner := func(_ *image.RGBA, inFightSpace bool) (c3.PauseExitKind, string) {
		if inFightSpace {
			t.Fatal("过场节流测试中不应收到 inFightSpace=true")
		}
		ocrCalls++
		return c3.ExitNone, ""
	}

	// 第 1~2 帧：闪烁保护，0 次 OCR。
	for i := range 2 {
		dec := guard.Evaluate(t0.Add(time.Duration(i*15)*time.Millisecond), false, false, nil, noBanner)
		if dec.RanOCR || dec.ShouldPressESC || !dec.PauseLockTimer {
			t.Fatalf("第 %d 帧闪烁保护异常: %+v", i+1, dec)
		}
	}
	if ocrCalls != 0 {
		t.Fatalf("闪烁保护期间期望 0 次 OCR，实际 %d 次", ocrCalls)
	}

	// 第 3 帧（t=30ms）：进入过场窗口，立即跑一次 OCR。
	d3 := guard.Evaluate(t0.Add(30*time.Millisecond), false, false, nil, noBanner)
	if d3.Kind != c3.ExitCutsceneWait || !d3.RanOCR || !d3.PauseLockTimer || d3.ShouldPressESC || ocrCalls != 1 {
		t.Fatalf("第 3 帧无 HUD 应立即执行一次 OCR: dec=%+v calls=%d", d3, ocrCalls)
	}

	// 随后 29 帧（每 15ms，共 435ms < 450ms）必须全部跳过 OCR。
	for step := 1; step <= 29; step++ {
		dec := guard.Evaluate(t0.Add(time.Duration(30+step*15)*time.Millisecond), false, false, nil, noBanner)
		if dec.Kind != c3.ExitCutsceneWait || dec.RanOCR || !dec.PauseLockTimer || dec.ShouldPressESC {
			t.Fatalf("过场第 %d 步（+%dms）应节流跳过 OCR: dec=%+v", step, step*15, dec)
		}
	}
	if ocrCalls != 1 {
		t.Fatalf("435ms 过场高频轮询内期望严格 1 次 OCR，实际 %d 次", ocrCalls)
	}

	// 到达 t=480ms（距上次过场 OCR 已满 450ms）放行第 2 次 OCR。
	dDue := guard.Evaluate(t0.Add(480*time.Millisecond), false, false, nil, noBanner)
	if dDue.Kind != c3.ExitCutsceneWait || !dDue.RanOCR || ocrCalls != 2 {
		t.Fatalf("+450ms 时应放行第 2 次过场 OCR: dec=%+v calls=%d", dDue, ocrCalls)
	}

	// HUD 恢复后再丢失时应重置过场节流，第 3 帧立刻重新检查。
	_ = guard.Evaluate(t0.Add(500*time.Millisecond), true, false, nil, noBanner)
	_ = guard.Evaluate(t0.Add(515*time.Millisecond), false, false, nil, noBanner)
	_ = guard.Evaluate(t0.Add(530*time.Millisecond), false, false, nil, noBanner)
	dNext := guard.Evaluate(t0.Add(545*time.Millisecond), false, false, nil, noBanner)
	if !dNext.RanOCR || ocrCalls != 3 {
		t.Fatalf("HUD 恢复后再次进入过场应在第 3 帧立即执行 OCR: dec=%+v calls=%d", dNext, ocrCalls)
	}
}

func TestReadHPPercent_WhiteFlashOverexposureReturnsUnknown(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	// 将血条周边区域涂成过曝纯白，模拟全屏白闪转场。
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := 660; y < 680; y++ {
		for x := 500; x < 780; x++ {
			img.SetRGBA(x, y, white)
		}
	}
	sensor := c3.NewCombatHUDSensor(c3.DefaultLayout())
	if hp, ok := sensor.ReadHPPercent(img, nil); ok {
		t.Fatalf("过曝纯白帧血条应返回未知（false），实际 hp=%.2f", hp)
	}
}

func TestLoadComboSchemeAndSharedProfiles(t *testing.T) {
	dataDir := filepath.Join("..", "..", "..", "data")
	chars, err := c3.LoadCharacterProfiles(dataDir)
	if err != nil || len(chars) == 0 {
		t.Fatalf("LoadCharacterProfiles 失败: err=%v len=%d", err, len(chars))
	}
	if ch, ok := c3.FindCharacterProfile(chars, "ashley"); !ok || ch.ID != "ashley" {
		t.Fatalf("期望找到 ashley 角色档案，实际 ok=%v ch=%+v", ok, ch)
	}

	schemePath := filepath.Join(dataDir, "combat", "schemes", "ashley_cordelia_cynthia_tinsley.json")
	scheme, err := c3.LoadComboScheme(schemePath)
	if err != nil {
		t.Fatalf("LoadComboScheme 失败: %v", err)
	}
	if scheme.DefaultMode != c3.CombatModeSimplifiedAssist {
		t.Fatalf("期望默认模式 simplified_assist，实际 %q", scheme.DefaultMode)
	}
	for _, id := range []string{"ashley", "cordelia", "cynthia_ii", "tinsley"} {
		if len(scheme.ResolveSteps(id, "", c3.CombatModeSimplifiedAssist)) == 0 {
			t.Fatalf("角色 %s 缺少 simplified_assist 连招步骤", id)
		}
		if len(scheme.ResolveSteps(id, "", c3.CombatModeClassicRotation)) == 0 {
			t.Fatalf("角色 %s 缺少 classic_rotation 连招步骤", id)
		}
	}
	if len(scheme.ResolveSteps("unknown_char", "healer", c3.CombatModeClassicRotation)) == 0 {
		t.Fatal("未知角色按 healer 职责兜底应返回连招步骤")
	}
}

func TestLoadCharacterProfiles_ProcessCacheHitAndInvalidation(t *testing.T) {
	tmp := t.TempDir()
	charDir := filepath.Join(tmp, "characters")
	if err := os.MkdirAll(charDir, 0o755); err != nil {
		t.Fatal(err)
	}
	profPath := filepath.Join(charDir, "profiles.json")
	v1 := `{"characters":[{"id":"alice","names":{"zh_cn":"爱丽丝","en_us":"Alice","aliases":["Ali"]}}]}`
	if err := os.WriteFile(profPath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}

	before := c3.ProfilesParseCount()
	got1, err := c3.LoadCharacterProfiles(tmp)
	if err != nil || len(got1) != 1 || got1[0].ID != "alice" {
		t.Fatalf("首次 LoadCharacterProfiles = (%+v, %v)", got1, err)
	}
	if c3.ProfilesParseCount() != before+1 {
		t.Fatalf("冷加载期望解析 1 次，实际增量 %d", c3.ProfilesParseCount()-before)
	}

	// 修改返回切片与嵌套别名切片，不得污染进程内缓存。
	got1[0].ID = "corrupted"
	got1[0].Names.Aliases[0] = "corrupted_alias"

	// 使用未清洗路径二次调用必须命中缓存（0 次额外解析）并返回干净副本。
	got2, err := c3.LoadCharacterProfiles(tmp + string(filepath.Separator) + ".")
	if err != nil || len(got2) != 1 || got2[0].ID != "alice" || got2[0].Names.Aliases[0] != "Ali" {
		t.Fatalf("缓存命中返回异常 = (%+v, %v)", got2, err)
	}
	if c3.ProfilesParseCount() != before+1 {
		t.Fatalf("缓存命中应为 0 次额外解析，实际增量 %d", c3.ProfilesParseCount()-before)
	}

	// 覆写文件并推进 mtime 后必须失效缓存并重新解析。
	v2 := `{"characters":[{"id":"alice","names":{"zh_cn":"爱丽丝","en_us":"Alice","aliases":["Ali"]}},{"id":"bob","names":{"zh_cn":"鲍勃","en_us":"Bob","aliases":[]}}]}`
	if err := os.WriteFile(profPath, []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(profPath, future, future)

	got3, err := c3.LoadCharacterProfiles(tmp)
	if err != nil || len(got3) != 2 || got3[1].ID != "bob" {
		t.Fatalf("重载 LoadCharacterProfiles = (%+v, %v)", got3, err)
	}
	if c3.ProfilesParseCount() != before+2 {
		t.Fatalf("缓存失效后期望总解析增量 2，实际 %d", c3.ProfilesParseCount()-before)
	}
}

func TestReadHPPercent_Full100PercentHPBarVsWhiteFlash(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 650; y < 690; y++ {
		for x := 500; x < 780; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 18, G: 20, B: 24, A: 255})
		}
	}
	for y := 668; y < 674; y++ {
		for x := 524; x < 756; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	sensor := c3.NewCombatHUDSensor(c3.DefaultLayout())
	hp, ok := sensor.ReadHPPercent(img, nil)
	if !ok || hp < 0.99 {
		t.Fatalf("深色 HUD 上的满血白条应返回 (~1.0, true)，实际 (%.3f, %v)", hp, ok)
	}
}
