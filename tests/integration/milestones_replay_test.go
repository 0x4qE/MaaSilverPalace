package integration_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
	maa "github.com/MaaXYZ/maa-framework-go/v4"
)

// 可用 1280×720 的实机截图检查培养目标、声望和悬赏空板识别。
func TestMilestonesAndBountyCaptureReplay(t *testing.T) {
	dir := os.Getenv("MAASP_REPLAY_CAPTURE_DIR")
	if testing.Short() || dir == "" {
		t.Skip("设置 MAASP_REPLAY_CAPTURE_DIR 后运行实机截图回放")
	}
	root := resolveRepoRoot(t)
	ensureMaaBinaryEnv(t, root)
	rt, err := host.NewRuntime(root, sharedLogUserDir)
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
	for _, bundle := range []string{"base", "en_us"} {
		job, err := res.PostBundle(filepath.Join(root, "assets", "resource", bundle))
		if err != nil || !job.Wait().Success() {
			t.Fatalf("加载 %s 失败：%v", bundle, err)
		}
	}
	sim := newInteractiveController("capture")
	ctrl, err := maa.NewCustomController(sim)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctrl.Destroy() }()
	if job, err := ctrl.PostConnect(); err != nil || !job.Wait().Success() {
		t.Fatalf("连接回放控制器失败：%v", err)
	}
	tasker, err := maa.NewTasker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tasker.Destroy() }()
	_ = tasker.BindResource(res)
	_ = tasker.BindController(ctrl)

	for _, tc := range []struct{ file, node string }{
		{"035652.png", "SP_Stamina_BuildTarget_WorldRow1"},
		{"035512.png", "SP_Stamina_BuildTarget_WorldMap"},
		{"040503.png", "SP_Milestones_声望_打开履历"},
		{"040539.png", "SP_Milestones_声望_打开履历"},
		{"040516.png", "SP_Milestones_声望_领取"},
		{"040543.png", "SP_Milestones_声望_领取"},
		{"040550.png", "SP_Milestones_声望_奖励确认"},
		{"040602.png", "SP_Bounty_公契墙无可用退出"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			img, err := vision.LoadImageRGBA(filepath.Join(dir, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			sim.frames["capture"] = img
			job, err := tasker.PostTask(tc.node, map[string]map[string]any{
				tc.node: {"action": map[string]any{"type": "DoNothing"}, "next": []string{}, "timeout": 3000, "post_delay": 0},
			})
			if err != nil || !job.Wait().Success() {
				for _, roi := range []maa.Rect{{40, 15, 150, 55}, {900, 430, 250, 35}, {920, 635, 215, 45}} {
					r, e := tasker.PostRecognition(maa.RecognitionTypeOCR, &maa.OCRParam{ROI: maa.NewTargetRect(roi)}, img)
					if e == nil && r.Wait().Success() {
						if detail, e := r.GetDetail(); e == nil && len(detail.Nodes) > 0 {
							if node, e := detail.Nodes[0].GetDetail(); e == nil && node.Recognition != nil {
								t.Logf("区域 %v：%s", roi, node.Recognition.DetailJson)
							}
						}
					}
				}
				t.Fatalf("识别 %s 失败：%v", tc.node, err)
			}
		})
	}
}
