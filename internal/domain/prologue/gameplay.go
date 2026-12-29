package prologue

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type promptKind int

const (
	noPrompt promptKind = iota
	grapplePrompt
	interactionPrompt
)

// 普通交互 [F] 提示（宝箱/对话/拾取）固定出现在中右窄区（实机标定 [620, 366, 20, 20] 附近），
// 先在此小 ROI 内完成 <0.8ms 本地匹配，仅当开启钩索时才扫全屏 interaction_key 区域。
var narrowInteractROI = [4]int{560, 290, 140, 160}

func hasPaidTerms(text string) bool {
	if _, blocked := platform.DetectSafetyRedlineText(text, false); blocked {
		return true
	}
	_, hit := vision.ContainsAnyNormalized(text, platform.AllLocaleTerms("safety.prologue_paid_extra"))
	return hit
}

func classifyPrompt(text string, framed bool) promptKind {
	// OCR 只识别钩索专属文字及付费/抽卡禁词；普通交互不限制名称。
	if hasPaidTerms(text) {
		return noPrompt
	}
	if !framed {
		if _, hit := vision.ContainsAnyNormalized(text, platform.AllLocaleTerms("prologue.grapple_prompts")); hit {
			return grapplePrompt
		}
		return noPrompt
	}
	// 没有可读名称时不能排除付费、抽卡选项，保持不触发。
	if vision.NormalizeText(text) == "" {
		return noPrompt
	}
	return interactionPrompt
}

func (r *assist) findInteractionKey(img *image.RGBA) (contract.Rect, error) {
	if r.opts.Interact {
		narrowSpec := templateSpec{ROI: narrowInteractROI, Threshold: r.tuning.InteractionKey.Threshold}
		box, err := r.matchAt(img, narrowSpec, contract.AnchorCenter, false, "f_keycap", "f_interact", "f_interact_en")
		if err != nil || !box.Empty() {
			return box, err
		}
	}
	if r.opts.Grapple {
		return r.matchAt(img, r.tuning.InteractionKey, contract.AnchorCenter, false, "f_keycap", "f_grapple", "f_grapple_en", "f_ascent_en")
	}
	return contract.Rect{}, nil
}

func (r *assist) isInWorldHUD(img *image.RGBA, now time.Time) (bool, error) {
	// 优先走纯 Go 内存本地匹配（<0.5ms，零 GPU OCR 开销）：
	// 右下 Tab 键帽 + 右上 Alt 键帽同时命中即可确认处于大世界探索界面。
	tab, err := r.matchAt(img, r.tuning.WorldTab, contract.AnchorRight, false, "world_tab")
	if err != nil {
		return false, err
	}
	if !tab.Empty() {
		alt, e := r.matchAt(img, r.tuning.WorldAlt, contract.AnchorRight, false, "world_alt")
		if e != nil {
			return false, e
		}
		if !alt.Empty() {
			r.worldOKUntil = now.Add(400 * time.Millisecond)
			return true, nil
		}
	}
	if now.Before(r.worldOKUntil) {
		return true, nil
	}
	world := r.layout.HUDROIs["world_wheel"]
	_, _, worldOK := r.eng.MatchKeywords(img, world.Rect(), contract.AnchorRight, world.Terms)
	if worldOK {
		r.worldOKUntil = now.Add(400 * time.Millisecond)
	}
	return worldOK, nil
}

func (r *assist) interaction(img *image.RGBA, now time.Time) (time.Duration, error) {
	start := time.Now()
	box, err := r.findInteractionKey(img)
	if err != nil || box.Empty() {
		r.promptRepeated = noPrompt
		return milliseconds(r.tuning.IdlePollMS), err
	}
	// 先做零 OCR 的交互框判定：未开启钩索且不存在普通交互外框时立即短路，零 GPU OCR 开销。
	o := r.tuning.InteractionFrameOffset
	frameSpec := templateSpec{ROI: [4]int{box.Right() + o[0], box.Center().Y + o[1], o[2], o[3]}, Threshold: r.tuning.InteractionFrameThreshold}
	frame, err := r.matchAt(img, frameSpec, contract.AnchorCenter, false, "interaction_frame")
	if err != nil {
		return milliseconds(r.tuning.IdlePollMS), err
	}
	if frame.Empty() && !r.opts.Grapple {
		r.promptRepeated = noPrompt
		return milliseconds(r.tuning.IdlePollMS), nil
	}
	if !frame.Empty() && !r.opts.Interact {
		r.promptRepeated = noPrompt
		return milliseconds(r.tuning.IdlePollMS), nil
	}

	worldOK, err := r.isInWorldHUD(img, now)
	if err != nil || !worldOK {
		return milliseconds(r.tuning.IdlePollMS), err
	}

	labelROI := contract.Rect{
		X: box.Right(), Y: max(box.Y-r.tuning.InteractionLabelPad, 0),
		W: min(r.tuning.InteractionLabelWidth, img.Bounds().Dx()-box.Right()), H: box.H + 2*r.tuning.InteractionLabelPad,
	}
	label, err := r.ocr(img, labelROI)
	if err != nil {
		return milliseconds(r.tuning.IdlePollMS), err
	}
	kind := classifyPrompt(label, !frame.Empty())
	if kind == noPrompt || kind == grapplePrompt && !r.opts.Grapple ||
		kind == interactionPrompt && !r.opts.Interact {
		r.promptRepeated = noPrompt
		return milliseconds(r.tuning.IdlePollMS), nil
	}
	if kind == r.promptRepeated && nearby(box.Center(), r.promptBox.Center(), r.tuning.InteractionStability) && now.Before(r.nextPrompt) {
		return milliseconds(r.tuning.IdlePollMS), nil
	}
	r.promptRepeated, r.promptBox = kind, box
	r.nextPrompt = now.Add(milliseconds(r.tuning.InteractionRepeatMS))
	r.sess.Diag().Emit("prologue", "interaction", map[string]any{
		"kind":       kind,
		"keycap":     box,
		"frame":      frame,
		"latency_ms": time.Since(start).Milliseconds(),
	})
	// 仅在大世界 HUD 与对应提示同时存在时按 F，不处理后续购买或抽卡弹窗。
	return milliseconds(r.tuning.InteractionDelayMS), r.sess.ClickKey(r.layout.Keymap.Interact)
}

func (r *assist) detectCombatHUD(img *image.RGBA) (earlySkill, fullSkill, hasHP bool) {
	vp := r.sess.Viewport()
	_, hasHP = r.hud.ReadHPPercent(img, vp)
	if box, err := r.match(img, "combat_e_icon", r.tuning.EarlySkillIcon, false); err == nil && !box.Empty() {
		earlySkill = true
	}
	if !earlySkill {
		if box, err := r.match(img, "combat_e_icon", r.tuning.FullSkillIcon, false); err == nil && !box.Empty() {
			fullSkill = true
		}
	}
	return earlySkill, fullSkill, hasHP
}

// combat 接入统一战斗内核 c3.CombatKernel（复用 SilverCue 音画融合预警、PreemptiveExecutor、
// SingleConsumerArbiter、ComboScheme 与主 C/切人逻辑），并通过纯 Go 内存 FastTerminalCheck
// 在剧情、教程或脱战/出现宝箱交互时即时让出控制权。
func (r *assist) combat(img *image.RGBA, now time.Time) (bool, time.Duration, error) {
	if r.combatKernel == nil {
		return false, milliseconds(r.tuning.IdlePollMS), nil
	}
	vp := r.sess.Viewport()
	earlySkill, fullSkill, hasHP := r.detectCombatHUD(img)
	inHUD := r.hud.InCombatHUD(img, vp) || earlySkill || fullSkill
	rd := r.radar.ReadMode(img, vp, false)
	if !inHUD && !rd.HasEnemy {
		return false, milliseconds(r.tuning.IdlePollMS), nil
	}
	reaction := r.qte.Detect(img)
	// 开荒漫游防误入战：存在真实敌人或 QTE 信号时立即入战；早期单人序章仅在具备血条、早期 E 技能图标
	// 且未出现 [F] 交互提示时入战，避免站在宝箱前误平 A 抢占交互。
	earlyEngagement := earlySkill && hasHP
	if earlyEngagement && (r.opts.Interact || r.opts.Grapple) {
		if box, err := r.findInteractionKey(img); err == nil && !box.Empty() {
			earlyEngagement = false
		}
	}
	if !rd.HasEnemy && reaction == c3.QTENone && !earlyEngagement {
		return false, milliseconds(r.tuning.IdlePollMS), nil
	}

	var cue *c3.SilverCueSensor
	if r.liveWin32 {
		cue = c3.StartLiveSilverCueSensor(r.sess)
		if cue != nil {
			defer cue.Close()
		}
	}

	mode := r.opts.resolvedCombatMode()
	r.sess.Diag().Emit("prologue", "combat_kernel_enter", map[string]any{
		"mode":        mode,
		"has_enemy":   rd.HasEnemy,
		"early_skill": earlySkill,
		"qte":         reaction,
		"silver_cue":  cue != nil,
	})

	lastActive := now
	const disengageGrace = 1200 * time.Millisecond
	out, err := r.combatKernel.Run(r.sess, c3.CombatKernelConfig{
		Timeout:           3 * time.Minute,
		Mode:              mode,
		ArenaMinimap:      false,
		MainDPSSlot:       r.opts.MainDPSSlot,
		AvatarMatcher:     r.avatarMatcher,
		IncludeSkill:      true,
		IncludeUltimate:   true,
		SilverCue:         cue,
		Scheme:            r.combatScheme,
		Diag:              r.sess.Diag(),
		FastTerminalCheck: true,
		CheckTerminal: func(frame *image.RGBA, tick int) (c3.CombatOutcome, bool) {
			if tick == 0 {
				return "", false
			}
			if r.hasStoryOrTutorialPrompt(frame) {
				return c3.CombatPaused, true
			}
			fEarly, fFull, fHP := r.detectCombatHUD(frame)
			fHUD := r.hud.InCombatHUD(frame, vp) || fEarly || fFull
			fRD := r.radar.ReadMode(frame, vp, false)
			fQTE := r.qte.Detect(frame)
			if !fHUD && !fHP && !fRD.HasEnemy && fQTE == c3.QTENone {
				return c3.CombatVictory, true
			}
			if fRD.HasEnemy || fQTE != c3.QTENone || (fEarly && fHP) {
				lastActive = time.Now()
				return "", false
			}
			if r.opts.Interact || r.opts.Grapple {
				if box, kErr := r.findInteractionKey(frame); kErr == nil && !box.Empty() {
					return c3.CombatVictory, true
				}
			}
			if time.Since(lastActive) >= disengageGrace {
				return c3.CombatVictory, true
			}
			return "", false
		},
	})
	r.sess.Diag().Emit("prologue", "combat_kernel_exit", map[string]any{
		"outcome": out,
		"err":     err,
	})
	return true, milliseconds(r.tuning.IdlePollMS), err
}
