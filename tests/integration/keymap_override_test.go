package integration_test

import (
	"image"
	"image/color"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

type keyRecordController struct {
	mu      sync.Mutex
	clicked []int32
}

func (k *keyRecordController) Connect() bool                     { return true }
func (k *keyRecordController) Connected() bool                   { return true }
func (k *keyRecordController) RequestUUID() (string, bool)       { return "key-rec-uuid", true }
func (k *keyRecordController) GetFeature() maa.ControllerFeature { return maa.ControllerFeatureNone }
func (k *keyRecordController) StartApp(string) bool              { return true }
func (k *keyRecordController) StopApp(string) bool               { return true }
func (k *keyRecordController) Screencap() (image.Image, bool) {
	return image.NewUniform(color.Black), true
}
func (k *keyRecordController) Click(int32, int32) bool                      { return true }
func (k *keyRecordController) Swipe(int32, int32, int32, int32, int32) bool { return true }
func (k *keyRecordController) TouchDown(int32, int32, int32, int32) bool    { return true }
func (k *keyRecordController) TouchMove(int32, int32, int32, int32) bool    { return true }
func (k *keyRecordController) TouchUp(int32) bool                           { return true }
func (k *keyRecordController) ClickKey(key int32) bool {
	k.mu.Lock()
	k.clicked = append(k.clicked, key)
	k.mu.Unlock()
	return true
}
func (k *keyRecordController) InputText(string) bool              { return true }
func (k *keyRecordController) KeyDown(int32) bool                 { return true }
func (k *keyRecordController) KeyUp(int32) bool                   { return true }
func (k *keyRecordController) Scroll(int32, int32) bool           { return true }
func (k *keyRecordController) RelativeMove(int32, int32) bool     { return true }
func (k *keyRecordController) Shell(string, int64) (string, bool) { return "", true }
func (k *keyRecordController) Inactive() bool                     { return true }
func (k *keyRecordController) GetInfo() (string, bool)            { return "{}", true }

type keymapProbeAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	bus   *platform.InputBus
}

func (a *keymapProbeAction) Run(ctx *maa.Context, _ *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, nil)
	if err != nil {
		return false
	}
	lay := c3.ResolveLayout(sess)
	act := c3.NewActuators(a.bus, a.cfg.C3, lay)
	if err := act.TapSkill(sess); err != nil {
		return false
	}
	if err := act.TapInteract(sess); err != nil {
		return false
	}
	if err := act.TapDodge(sess); err != nil {
		return false
	}
	return true
}

func TestKeymapPipelineOverrideReachesActuators(t *testing.T) {
	root := resolveRepoRoot(t)
	ensureMaaBinaryEnv(t, root)
	rt, err := host.NewRuntime(root, sharedLogUserDir)
	if err != nil {
		t.Fatalf("host.NewRuntime: %v", err)
	}
	defer rt.Close()
	if err := rt.InitMaa(); err != nil {
		t.Fatalf("rt.InitMaa: %v", err)
	}
	paths := rt.Paths
	res, err := maa.NewResource()
	if err != nil {
		t.Fatalf("NewResource: %v", err)
	}
	defer func() { _ = res.Destroy() }()

	if job, err := res.PostBundle(filepath.Join(root, "assets", "resource", "base")); err != nil || !job.Wait().Success() {
		t.Fatalf("PostBundle failed: %v", err)
	}
	cfg := config.Default()
	cfg.Input.Keymap = map[string]string{
		"dodge": "86", // 'V' via config.Input.Keymap
	}
	bus := platform.NewInputBus(cfg.Input, "", "")
	if err := res.RegisterCustomAction("SP_Test_KeymapProbe", &keymapProbeAction{cfg: cfg, paths: paths, bus: bus}); err != nil {
		t.Fatalf("RegisterCustomAction: %v", err)
	}

	rec := &keyRecordController{}
	ctrl, err := maa.NewCustomController(rec)
	if err != nil {
		t.Fatalf("NewCustomController: %v", err)
	}
	defer func() { _ = ctrl.Destroy() }()
	if job, err := ctrl.PostConnect(); err != nil || !job.Wait().Success() {
		t.Fatalf("ctrl connect failed: %v", err)
	}
	tasker, err := maa.NewTasker()
	if err != nil {
		t.Fatalf("NewTasker: %v", err)
	}
	defer func() { _ = tasker.Destroy() }()
	if err := tasker.BindResource(res); err != nil {
		t.Fatalf("BindResource: %v", err)
	}
	if err := tasker.BindController(ctrl); err != nil {
		t.Fatalf("BindController: %v", err)
	}

	override := map[string]any{
		"__TestKeymapEntry": map[string]any{
			"action":        "Custom",
			"custom_action": "SP_Test_KeymapProbe",
		},
		"__AutoFightActionSkill": map[string]any{
			"action": "ClickKey",
			"key":    82, // 'R'
		},
		"__NavActionInteract": map[string]any{
			"action": "ClickKey",
			"key":    71, // 'G'
		},
	}
	job, err := tasker.PostTask("__TestKeymapEntry", override)
	if err != nil {
		t.Fatalf("PostTask: %v", err)
	}
	if !job.Wait().Success() {
		t.Fatalf("task failed: %v", job.Wait())
	}

	rec.mu.Lock()
	got := slices.Clone(rec.clicked)
	rec.mu.Unlock()

	want := []int32{82, 71, 86}
	if !slices.Equal(got, want) {
		t.Fatalf("pressed VKs = %v, want %v (skill=R/82 via pipeline_override, interact=G/71 via pipeline_override, dodge=V/86 via config.Input.Keymap)", got, want)
	}
}
