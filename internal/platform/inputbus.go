package platform

import (
	"context"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// Virtual key constants (Win32 VK codes used across Win32 and Linux use_win32_vk_code=true controllers).
const (
	VKEscape = 0x1B
	VKSpace  = 0x20
	VKShift  = 0x10
	VKLShift = 0xA0
	VKCtrl   = 0x11
	VKAlt    = 0x12
	VKTab    = 0x09
	VKReturn = 0x0D
	VK1      = 0x31
	VK2      = 0x32
	VK3      = 0x33
	VK4      = 0x34
	VKA      = 0x41
	VKD      = 0x44
	VKE      = 0x45
	VKF      = 0x46
	VKG      = 0x47
	VKM      = 0x4D
	VKQ      = 0x51
	VKS      = 0x53
	VKV      = 0x56
	VKW      = 0x57
	VKF1     = 0x70
	VKF2     = 0x71
	VKF3     = 0x72
	VKF4     = 0x73
)

var namedVKMap = map[string]int{
	"ESC":    VKEscape,
	"ESCAPE": VKEscape,
	"SPACE":  VKSpace,
	"SHIFT":  VKShift,
	"LSHIFT": VKLShift,
	"CTRL":   VKCtrl,
	"ALT":    VKAlt,
	"TAB":    VKTab,
	"ENTER":  VKReturn,
	"RETURN": VKReturn,
	"1":      VK1,
	"2":      VK2,
	"3":      VK3,
	"4":      VK4,
	"A":      VKA,
	"D":      VKD,
	"E":      VKE,
	"F":      VKF,
	"G":      VKG,
	"M":      VKM,
	"Q":      VKQ,
	"S":      VKS,
	"V":      VKV,
	"W":      VKW,
	"F1":     VKF1,
	"F2":     VKF2,
	"F3":     VKF3,
	"F4":     VKF4,
}

func ResolveVK(name string) (int, bool) {
	vk, ok := namedVKMap[strings.ToUpper(strings.TrimSpace(name))]
	return vk, ok
}

type MouseButton string

const (
	MouseLeft   MouseButton = "left"
	MouseRight  MouseButton = "right"
	MouseMiddle MouseButton = "middle"
)

// InputBus arbitrates foreground-safe keyboard and mouse input injection with strict ownership
// tracking so ReleaseOwned() only releases keys/buttons actually held by this bus.
type InputBus struct {
	mu                  sync.Mutex
	leaseDepth          int
	heldKeys            map[int]struct{}
	heldMouse           map[string]struct{}
	restoreFocus        func()
	gameClassRe         string
	gameTitleRe         string
	compiledClassRe     *regexp.Regexp
	compiledTitleRe     *regexp.Regexp
	compiledRegexFailed bool
	cfg                 config.InputConfig

	// Injectable OS transport hooks (default to Win32 SendInput helpers).
	keyDownFn      func(vk int) bool
	keyUpFn        func(vk int) bool
	keyTapFn       func(vk int, hold time.Duration) bool
	keyHoldFn      func(vk int, hold time.Duration) bool
	keyHoldChordFn func(primaryVK, modVK int, hold time.Duration) bool
	mouseDownFn    func(btn MouseButton) bool
	mouseUpFn      func(btn MouseButton) bool
	mouseBtnFn     func(btn MouseButton, hold time.Duration) bool
	mouseDownAtFn  func(classRe, titleRe string, rx, ry float64, btn MouseButton) bool
	mouseMoveRelFn func(dx, dy, quantum int) bool
	mouseWheelFn   func(delta int) bool
	parkCursorFn   func(classRe, titleRe string)
	dragFn         func(classRe, titleRe string, x1, y1, x2, y2 float64, dur time.Duration) bool
	foregroundFn   func() bool
	acquireFGFn    func(classRe, titleRe string, settle time.Duration) func()
}

func NewInputBus(cfg config.InputConfig, gameClassRe, gameTitleRe string) *InputBus {
	var compiledClassRe, compiledTitleRe *regexp.Regexp
	var regexFailed bool
	if gameClassRe != "" {
		if re, err := regexp.Compile(gameClassRe); err != nil {
			regexFailed = true
		} else {
			compiledClassRe = re
		}
	}
	if gameTitleRe != "" {
		if re, err := regexp.Compile(gameTitleRe); err != nil {
			regexFailed = true
		} else {
			compiledTitleRe = re
		}
	}
	b := &InputBus{
		cfg:                 cfg,
		gameClassRe:         gameClassRe,
		gameTitleRe:         gameTitleRe,
		compiledClassRe:     compiledClassRe,
		compiledTitleRe:     compiledTitleRe,
		compiledRegexFailed: regexFailed,
		heldKeys:            make(map[int]struct{}),
		heldMouse:           make(map[string]struct{}),
	}
	b.keyDownFn = sendOSScancodeDown
	b.keyUpFn = sendOSScancodeUp
	b.keyTapFn = sendOSScancodeTap
	b.keyHoldFn = sendOSScancodeHold
	b.keyHoldChordFn = sendOSScancodeHoldChord
	b.mouseDownFn = sendOSMouseDown
	b.mouseUpFn = sendOSMouseUp
	b.mouseBtnFn = sendOSMouseButton
	b.mouseDownAtFn = sendOSMouseDownAt
	b.mouseMoveRelFn = sendOSRelativeMouseMove
	b.mouseWheelFn = sendOSMouseWheel
	b.parkCursorFn = parkOSCursorInWindow
	b.dragFn = sendOSDrag
	b.foregroundFn = func() bool {
		if b.compiledRegexFailed {
			return false
		}
		return isOSWindowForeground(b.compiledClassRe, b.compiledTitleRe)
	}
	b.acquireFGFn = acquireOSForeground
	return b
}

// Close releases any owned keys/buttons still held by this InputBus.
func (b *InputBus) Close() {
	b.ReleaseOwned()
}

func (b *InputBus) osInputAllowed() bool {
	return os.Getenv("MAASP_DISABLE_OS_INPUT") != "1" &&
		b.gameClassRe != "" && b.gameClassRe != "^$" &&
		b.gameTitleRe != "" && b.gameTitleRe != "^$"
}

// VerifyForeground confirms the target game window currently owns desktop foreground focus.
// When focus is lost, callers must abort injection and release only owned keys without stealing focus back.
func (b *InputBus) VerifyForeground() bool {
	if b.foregroundFn == nil {
		return false
	}
	return b.foregroundFn()
}

// HoldKey presses vk and records ownership in heldKeys. If OS injection is enabled and the game
// window does not own foreground focus, injection is aborted and any owned keys are released.
func (b *InputBus) HoldKey(vk int) error {
	if b.osInputAllowed() && !b.VerifyForeground() {
		b.ReleaseOwned()
		return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before HoldKey")
	}
	b.mu.Lock()
	if b.heldKeys == nil {
		b.heldKeys = make(map[int]struct{})
	}
	b.heldKeys[vk] = struct{}{}
	downFn := b.keyDownFn
	b.mu.Unlock()

	if downFn != nil && b.osInputAllowed() {
		if !downFn(vk) {
			b.mu.Lock()
			delete(b.heldKeys, vk)
			b.mu.Unlock()
			return contract.NewFault(contract.ErrControllerFailed, "OS key down failed")
		}
	}
	return nil
}

// ReleaseKey sends KeyUp for vk only if vk is currently owned in heldKeys.
func (b *InputBus) ReleaseKey(vk int) error {
	b.mu.Lock()
	_, owned := b.heldKeys[vk]
	if owned {
		delete(b.heldKeys, vk)
	}
	upFn := b.keyUpFn
	b.mu.Unlock()

	if !owned {
		return nil
	}
	if upFn != nil {
		_ = upFn(vk)
	}
	return nil
}

// ReleaseOwned sends KeyUp / MouseUp strictly for keys and mouse buttons currently tracked in
// heldKeys / heldMouse. Never broadcasts unheld W/A/S/D/Shift/Alt key-ups to the desktop.
func (b *InputBus) ReleaseOwned() {
	b.mu.Lock()
	keys := make([]int, 0, len(b.heldKeys))
	for vk := range b.heldKeys {
		keys = append(keys, vk)
		delete(b.heldKeys, vk)
	}
	btns := make([]string, 0, len(b.heldMouse))
	for btn := range b.heldMouse {
		btns = append(btns, btn)
		delete(b.heldMouse, btn)
	}
	upKeyFn := b.keyUpFn
	upMouseFn := b.mouseUpFn
	b.mu.Unlock()

	for _, vk := range keys {
		if upKeyFn != nil {
			_ = upKeyFn(vk)
		}
	}
	for _, btn := range btns {
		if upMouseFn != nil {
			_ = upMouseFn(MouseButton(btn))
		}
	}
}

// PressKeyContext holds vk for up to hold duration, aborting immediately on ctx cancellation
// and releasing vk on exit.
func (b *InputBus) PressKeyContext(ctx context.Context, vk int, hold time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.HoldKey(vk); err != nil {
		return err
	}
	defer func() { _ = b.ReleaseKey(vk) }()

	if hold <= 0 {
		return nil
	}
	timer := time.NewTimer(hold)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WithKBMLease acquires a foreground keyboard/mouse lease.
func (b *InputBus) WithKBMLease(sess *Session, fn func() error) error {
	return b.WithForegroundLease(sess, fn)
}

// With3DLease acquires a foreground keyboard/mouse lease for 3D movement/camera actions.
func (b *InputBus) With3DLease(sess *Session, fn func() error) error {
	return b.WithForegroundLease(sess, fn)
}

// WithForegroundLease acquires a re-entrant foreground OS window lease, releases only owned
// held keys/buttons on exit (including panics), calls PostInactive(), and restores prior focus.
func (b *InputBus) WithForegroundLease(sess *Session, fn func() error) error {
	if sess != nil && sess.Paths().Controller.Name == "Win32-Background" {
		return contract.NewFault(contract.ErrControllerFailed, "此操作需要选择前台窗口控制器")
	}
	b.mu.Lock()
	firstAcquire := b.leaseDepth == 0
	b.leaseDepth++
	if firstAcquire && b.osInputAllowed() && b.acquireFGFn != nil {
		b.restoreFocus = b.acquireFGFn(b.gameClassRe, b.gameTitleRe, time.Duration(b.cfg.ForegroundSettleMs)*time.Millisecond)
	}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		b.leaseDepth--
		releaseNow := b.leaseDepth == 0
		restore := b.restoreFocus
		if releaseNow {
			b.restoreFocus = nil
		}
		b.mu.Unlock()
		if releaseNow {
			b.ReleaseOwned()
			if sess != nil {
				sess.Inactive()
			}
			if restore != nil {
				restore()
			}
		}
	}()

	return fn()
}

func (b *InputBus) TapKey(sess *Session, vk int, holdMs int) error {
	if holdMs <= 0 {
		holdMs = b.cfg.KeyTapHoldMs
	}
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	tapFn := b.keyTapFn
	b.mu.Unlock()

	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before TapKey")
		}
		if tapFn != nil && tapFn(vk, time.Duration(holdMs)*time.Millisecond) {
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	return sess.ClickKey(vk)
}

func (b *InputBus) BeginHoldKey(sess *Session, vk int) error {
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	downFn := b.keyDownFn
	b.mu.Unlock()

	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before BeginHoldKey")
		}
		if downFn != nil && downFn(vk) {
			b.mu.Lock()
			if b.heldKeys == nil {
				b.heldKeys = make(map[int]struct{})
			}
			b.heldKeys[vk] = struct{}{}
			b.mu.Unlock()
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	return sess.KeyDown(vk)
}

func (b *InputBus) EndHoldKey(sess *Session, vk int) error {
	b.mu.Lock()
	_, owned := b.heldKeys[vk]
	if owned {
		delete(b.heldKeys, vk)
	}
	upFn := b.keyUpFn
	b.mu.Unlock()

	if owned && b.osInputAllowed() && upFn != nil && upFn(vk) {
		return nil
	}
	if sess == nil {
		return nil
	}
	return sess.KeyUp(vk)
}

// HoldKeyDuration holds vk for hold duration (interruptible when using Session fallback).
func (b *InputBus) HoldKeyDuration(sess *Session, vk int, hold time.Duration) error {
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	holdFn := b.keyHoldFn
	b.mu.Unlock()

	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before HoldKeyDuration")
		}
		if holdFn != nil && holdFn(vk, hold) {
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	if err := sess.KeyDown(vk); err != nil {
		return err
	}
	defer func() { _ = sess.KeyUp(vk) }()
	return sess.SleepInterruptible(hold)
}

// BeginHoldMouseRef presses a mouse button at a reference coordinate under foreground lease.
func (b *InputBus) BeginHoldMouseRef(sess *Session, refX, refY int, anchor contract.AnchorMode, btn MouseButton) error {
	if sess == nil {
		return nil
	}
	w, h := sess.FrameSize()
	if w <= 0 || h <= 0 {
		return nil
	}
	p := sess.Viewport().MapPoint(contract.Point{X: refX, Y: refY}, w, h, anchor)
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	downAtFn := b.mouseDownAtFn
	b.mu.Unlock()
	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before BeginHoldMouseRef")
		}
		if downAtFn != nil && downAtFn(b.gameClassRe, b.gameTitleRe, float64(p.X)/float64(w), float64(p.Y)/float64(h), btn) {
			b.mu.Lock()
			if b.heldMouse == nil {
				b.heldMouse = make(map[string]struct{})
			}
			b.heldMouse[string(btn)] = struct{}{}
			b.mu.Unlock()
		}
	}
	return nil
}

// EndHoldMouseRef releases a mouse button only if currently owned by this InputBus.
func (b *InputBus) EndHoldMouseRef(_ *Session, btn MouseButton) error {
	b.mu.Lock()
	_, owned := b.heldMouse[string(btn)]
	if owned {
		delete(b.heldMouse, string(btn))
	}
	upFn := b.mouseUpFn
	b.mu.Unlock()
	if owned && upFn != nil {
		_ = upFn(btn)
	}
	return nil
}

// BeginHoldMouseButton presses a mouse button without moving the cursor under foreground lease.
func (b *InputBus) BeginHoldMouseButton(_ *Session, btn MouseButton) error {
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	_, already := b.heldMouse[string(btn)]
	downFn := b.mouseDownFn
	b.mu.Unlock()
	if already {
		return nil
	}
	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before BeginHoldMouseButton")
		}
		if downFn != nil && downFn(btn) {
			b.mu.Lock()
			if b.heldMouse == nil {
				b.heldMouse = make(map[string]struct{})
			}
			b.heldMouse[string(btn)] = struct{}{}
			b.mu.Unlock()
		}
	}
	return nil
}

func (b *InputBus) EndHoldMouseButton(sess *Session, btn MouseButton) error {
	return b.EndHoldMouseRef(sess, btn)
}

func (b *InputBus) ClickMouseButton(sess *Session, btn MouseButton, holdMs int) error {
	if holdMs <= 0 {
		holdMs = b.cfg.MouseHoldMs
	}
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	btnFn := b.mouseBtnFn
	b.mu.Unlock()

	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before ClickMouseButton")
		}
		if btnFn != nil && btnFn(btn, time.Duration(holdMs)*time.Millisecond) {
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	w, h := sess.FrameSize()
	return sess.ClickActual(w/2, h/2, false)
}

func (b *InputBus) RotateCameraDelta(sess *Session, dx, dy int) error {
	if dx == 0 && dy == 0 {
		return nil
	}
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	moveRelFn := b.mouseMoveRelFn
	b.mu.Unlock()

	quantum := 0
	if sess != nil {
		quantum = sess.Config().C3.Calibration.MouseStepQuantumPx
	}
	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before RotateCameraDelta")
		}
		if moveRelFn != nil && moveRelFn(dx, dy, quantum) {
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	w, h := sess.FrameSize()
	cx, cy := w/2, h/2
	tx := clampInt(cx+dx/4, 64, max(w-64, 65))
	ty := clampInt(cy+dy/4, 96, max(h-64, 97))
	return sess.SwipeActual(cx, cy, tx, ty, 60*time.Millisecond, false)
}

func (b *InputBus) ClickRef(sess *Session, refX, refY int, anchor contract.AnchorMode, allowRedline bool) error {
	if sess == nil {
		return nil
	}
	return sess.ClickRef(refX, refY, anchor, allowRedline)
}

// MouseWheel parks the cursor inside the game window center and dispatches a vertical wheel scroll delta.
func (b *InputBus) MouseWheel(sess *Session, delta int) error {
	if delta == 0 || sess == nil {
		return nil
	}
	if !b.osInputAllowed() {
		return nil
	}
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	parkFn := b.parkCursorFn
	wheelFn := b.mouseWheelFn
	b.mu.Unlock()
	if inForeground {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before MouseWheel")
		}
		if parkFn != nil {
			parkFn(b.gameClassRe, b.gameTitleRe)
		}
		if wheelFn != nil {
			_ = wheelFn(delta)
		}
		return nil
	}
	return b.WithForegroundLease(sess, func() error {
		if parkFn != nil {
			parkFn(b.gameClassRe, b.gameTitleRe)
		}
		if wheelFn != nil {
			_ = wheelFn(delta)
		}
		return nil
	})
}

// DragRef maps reference endpoints under anchor and performs a smooth OS SendInput drag
// (falling back to SwipeActual on headless/non-Windows), then waits settleMs.
func (b *InputBus) DragRef(sess *Session, x1, y1, x2, y2 int, anchor contract.AnchorMode, dur time.Duration, settleMs int, allowRedline bool) error {
	if sess == nil {
		return nil
	}
	w, h := sess.FrameSize()
	vp := sess.Viewport()
	p1 := vp.MapPoint(contract.Point{X: x1, Y: y1}, w, h, anchor)
	p2 := vp.MapPoint(contract.Point{X: x2, Y: y2}, w, h, anchor)
	if dur <= 0 {
		dur = 320 * time.Millisecond
	}
	b.mu.Lock()
	dragFn := b.dragFn
	b.mu.Unlock()
	draggedOS := false
	if b.osInputAllowed() && w > 0 && h > 0 && dragFn != nil {
		rx1, ry1 := float64(p1.X)/float64(w), float64(p1.Y)/float64(h)
		rx2, ry2 := float64(p2.X)/float64(w), float64(p2.Y)/float64(h)
		_ = b.WithForegroundLease(sess, func() error {
			if !b.VerifyForeground() {
				b.ReleaseOwned()
				return nil
			}
			draggedOS = dragFn(b.gameClassRe, b.gameTitleRe, rx1, ry1, rx2, ry2, dur)
			return nil
		})
	}
	if !draggedOS {
		if err := sess.SwipeActual(p1.X, p1.Y, p2.X, p2.Y, dur, allowRedline); err != nil {
			return err
		}
	}
	if settleMs > 0 {
		return sess.SleepInterruptible(time.Duration(settleMs) * time.Millisecond)
	}
	return nil
}

// HoldChord holds modVK alongside primaryVK for hold duration (e.g. W + Shift sprint).
func (b *InputBus) HoldChord(sess *Session, primaryVK, modVK int, hold time.Duration) error {
	if modVK == 0 || modVK == primaryVK {
		return b.HoldKeyDuration(sess, primaryVK, hold)
	}
	b.mu.Lock()
	inForeground := b.leaseDepth > 0
	chordFn := b.keyHoldChordFn
	b.mu.Unlock()
	if inForeground && b.osInputAllowed() {
		if !b.VerifyForeground() {
			b.ReleaseOwned()
			return contract.NewFault(contract.ErrControllerFailed, "foreground window focus lost before HoldChord")
		}
		if chordFn != nil && chordFn(primaryVK, modVK, hold) {
			return nil
		}
	}
	if sess == nil {
		return nil
	}
	if err := sess.KeyDown(modVK); err != nil {
		return err
	}
	defer func() { _ = sess.KeyUp(modVK) }()
	if err := sess.KeyDown(primaryVK); err != nil {
		return err
	}
	defer func() { _ = sess.KeyUp(primaryVK) }()
	return sess.SleepInterruptible(hold)
}
