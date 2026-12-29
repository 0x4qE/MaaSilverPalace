package ariadne

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func (sg *SettingsGuard) detectTab(eng *vision.Engine, img *image.RGBA, roi contract.Rect) int {
	for _, t := range sg.layout.Tabs {
		if _, _, ok := eng.MatchKeywords(img, roi, sg.layout.TabHeaderAnchor, t.Keywords); ok {
			return t.Index
		}
	}
	return -1
}

func (sg *SettingsGuard) doCapture(sess *platform.Session) (*image.RGBA, error) {
	if sg.captureFn != nil {
		return sg.captureFn()
	}
	if sess == nil {
		return nil, contract.NewFault(contract.ErrControllerFailed, "settings guard: nil session")
	}
	return sess.Capture()
}

func (sg *SettingsGuard) doTapKey(sess *platform.Session, bus *platform.InputBus, vk int) error {
	if sg.tapKeyFn != nil {
		return sg.tapKeyFn(vk)
	}
	if bus == nil {
		return nil
	}
	return bus.TapKey(sess, vk, 0)
}

func (sg *SettingsGuard) doClickRef(sess *platform.Session, bus *platform.InputBus, x, y int, anchor contract.AnchorMode, allowRedline bool) error {
	if sg.clickRefFn != nil {
		return sg.clickRefFn(x, y, anchor, allowRedline)
	}
	if bus == nil {
		return nil
	}
	return bus.ClickRef(sess, x, y, anchor, allowRedline)
}

func (sg *SettingsGuard) doSleep(sess *platform.Session, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if sg.sleepFn != nil {
		return sg.sleepFn(d)
	}
	if sess == nil {
		return nil
	}
	return sess.SleepInterruptible(d)
}

func (sg *SettingsGuard) doNow() time.Time {
	if sg.nowFn != nil {
		return sg.nowFn()
	}
	return time.Now()
}

func (sg *SettingsGuard) pollUntil(sess *platform.Session, timeout, step time.Duration, check func() bool) (bool, error) {
	if step <= 0 {
		step = 200 * time.Millisecond
	}
	deadline := sg.doNow().Add(max(timeout, step))
	for {
		rem := deadline.Sub(sg.doNow())
		if rem <= 0 {
			return false, nil
		}
		if err := sg.doSleep(sess, min(step, rem)); err != nil {
			return false, err
		}
		if check() {
			return true, nil
		}
		if sess != nil && sess.Stopping() {
			return false, contract.NewFault(contract.ErrCancelled, "settings guard stopped")
		}
	}
}

// OpenSettings 轮询检测并打开设置界面，已在设置页签中时立即短路返回。
func (sg *SettingsGuard) OpenSettings(eng *vision.Engine, bus *platform.InputBus) error {
	if eng == nil {
		return contract.NewFault(contract.ErrConfigInvalid, "settings guard: nil vision engine")
	}
	sess := eng.Session()
	headerROI, escROI, tm := contract.RectFromArray(sg.layout.TabHeaderROI), contract.RectFromArray(sg.layout.EscMenuROI), sg.layout.Timings
	const pollStep = 200 * time.Millisecond

	matchTab := func(img *image.RGBA) bool {
		return img != nil && sg.detectTab(eng, img, headerROI) >= 0
	}
	matchEsc := func(img *image.RGBA) bool {
		if img == nil {
			return false
		}
		_, _, ok := eng.MatchKeywords(img, escROI, contract.AnchorCenter, sg.layout.EscMenuTerms)
		return ok
	}

	inEsc, sentEsc := false, false
	if img, err := sg.doCapture(sess); err == nil {
		if matchTab(img) {
			return nil
		}
		inEsc = matchEsc(img)
	}

	if !inEsc {
		if err := sg.doTapKey(sess, bus, sg.layout.VK.Esc); err != nil {
			return err
		}
		sentEsc = true
		escTimeout := time.Duration(max(tm.EscFadeMs+max(tm.OpenPollAttempts-1, 1)*tm.EscPollMs, 1500)) * time.Millisecond
		tabReady := false
		hit, err := sg.pollUntil(sess, escTimeout, pollStep, func() bool {
			img, cErr := sg.doCapture(sess)
			if cErr != nil {
				return false
			}
			if matchTab(img) {
				tabReady = true
				return true
			}
			return matchEsc(img)
		})
		if err != nil {
			return err
		}
		if tabReady {
			return nil
		}
		inEsc = hit
	}
	if !inEsc {
		return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: ESC menu not visible")
	}
	if sentEsc {
		// ESC 菜单文字已渲染后短暂等待可交互就绪。
		settleMs := min(max(tm.EscReadySettleMs, 0), 200)
		if err := sg.doSleep(sess, time.Duration(settleMs)*time.Millisecond); err != nil {
			return err
		}
	}

	gearAttempts := max(tm.GearClickAttempts, 1)
	gearTimeout := time.Duration(max(tm.GearOpenMs+2*tm.GearPollMs, 1500)) * time.Millisecond
	for attempt := range gearAttempts {
		if err := sg.doClickRef(sess, bus, sg.layout.EscSettingsGearXY[0], sg.layout.EscSettingsGearXY[1], sg.layout.EscSettingsGearAnchor, false); err != nil {
			return err
		}
		hit, err := sg.pollUntil(sess, gearTimeout, pollStep, func() bool {
			img, cErr := sg.doCapture(sess)
			return cErr == nil && matchTab(img)
		})
		if err != nil {
			return err
		}
		if hit {
			return nil
		}
		if attempt >= gearAttempts-1 {
			break
		}
		if img, cErr := sg.doCapture(sess); cErr != nil || !matchEsc(img) {
			break
		}
	}
	if img, cErr := sg.doCapture(sess); cErr == nil && matchEsc(img) {
		_ = sg.doTapKey(sess, bus, sg.layout.VK.Esc)
		_ = sg.doSleep(sess, time.Duration(min(max(tm.ExitSettleMs, 200), 400))*time.Millisecond)
	}
	return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: settings tab header not visible")
}

// navigateToTab 沿环形设置页签表走最短路径切换至目标页签。
func (sg *SettingsGuard) navigateToTab(eng *vision.Engine, bus *platform.InputBus, targetIdx int, poll time.Duration) error {
	sess := eng.Session()
	ring, headerROI, misses := max(len(sg.layout.Tabs), sess.Config().Navigation.SettingsTabRingSize), contract.RectFromArray(sg.layout.TabHeaderROI), 0
	for range ring + 1 {
		img, err := sess.Capture()
		if err != nil {
			return err
		}
		curIdx := sg.detectTab(eng, img, headerROI)
		if curIdx == targetIdx {
			return nil
		}
		if curIdx < 0 {
			misses++
			if misses >= 2 {
				return contract.NewFault(contract.ErrNavigationTimeout, "settings guard: lost tab header")
			}
		} else {
			misses = 0
		}
		vk := sg.layout.VK.Next
		if curIdx >= 0 && (curIdx-targetIdx+ring)%ring < (targetIdx-curIdx+ring)%ring {
			vk = sg.layout.VK.Prev
		}
		if err := bus.TapKey(sess, vk, 0); err != nil {
			return err
		}
		if err := sess.SleepInterruptible(max(poll, time.Duration(sg.layout.Timings.TabStepMs)*time.Millisecond)); err != nil {
			return err
		}
	}
	return contract.NewFault(contract.ErrNavigationTimeout, "failed to reach target settings tab")
}
