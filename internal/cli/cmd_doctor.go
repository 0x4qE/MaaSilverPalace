package cli

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// runDevNoun 处理开发调试与现场诊断子命令（agent-server、diag、snap、capture-av、run-task）。
func runDevNoun(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitResult(stderr, false, "dev", nil, contract.NewFault(contract.ErrConfigInvalid, "expected: agent-server | diag | snap | capture-av | run-task"))
	}
	verb := args[0]
	rest := args[1:]

	switch verb {
	case "agent-server":
		if len(rest) == 0 {
			return emitResult(stderr, false, "dev.agent-server", nil, contract.NewFault(contract.ErrConfigInvalid, "usage: maasp dev agent-server <socket_id>"))
		}
		return runAgentMode(rest[0], stderr)

	case "diag":
		fs := flag.NewFlagSet("dev diag", flag.ContinueOnError)
		userDir := fs.String("user-dir", "", "optional PI_USER_DATA_DIR override")
		limit := fs.Int("limit", 25, "max recent records")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		paths := platform.DiscoverPaths("", *userDir)
		diagPath := paths.UserDataPath("debug", "diag.jsonl")
		lines := tailFileLines(diagPath, max(*limit, 1))
		return emitResult(stdout, *asJSON, "dev.diag", map[string]any{"path": diagPath, "records": lines}, nil)

	case "snap":
		return runDevSnap(rest, stdout, stderr)

	case "capture-av":
		return runDevCaptureAV(rest, stdout, stderr)

	case "run-task":
		return runDevRunTask(rest, stdout, stderr)

	default:
		return emitResult(stderr, false, "dev."+verb, nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown dev subcommand %q", verb)))
	}
}

func runDevSnap(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dev snap", flag.ContinueOnError)
	outPath := fs.String("out", "", "output PNG path")
	channel := fs.String("channel", "official_cn", "channel ID")
	userDir := fs.String("user-dir", "", "optional PI_USER_DATA_DIR override")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	if *outPath == "" {
		return emitResult(stderr, *asJSON, "dev.snap", nil, contract.NewFault(contract.ErrConfigInvalid, "missing --out <path.png>"))
	}
	rt, err := host.NewRuntime("", *userDir)
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.snap", nil, err)
	}
	defer rt.Close()

	res, snapErr := rt.SnapLiveWindow(contract.ParseChannelID(*channel), *outPath)
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.snap", res, snapErr)
}

func runDevCaptureAV(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dev capture-av", flag.ContinueOnError)
	outDir := fs.String("out-dir", "", "output directory for frames/, index.jsonl, and audio.wav")
	durationStr := fs.String("duration", "20s", "capture duration (e.g. 20s)")
	fps := fs.Int("fps", 20, "target video capture FPS")
	channel := fs.String("channel", "official_cn", "channel ID")
	userDir := fs.String("user-dir", "", "optional PI_USER_DATA_DIR override")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	if *outDir == "" {
		return emitResult(stderr, *asJSON, "dev.capture-av", nil, contract.NewFault(contract.ErrConfigInvalid, "missing --out-dir <dir>"))
	}
	dur, err := time.ParseDuration(*durationStr)
	if err != nil || dur <= 0 {
		return emitResult(stderr, *asJSON, "dev.capture-av", nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("invalid --duration %q", *durationStr)))
	}
	rt, err := host.NewRuntime("", *userDir)
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.capture-av", nil, err)
	}
	defer rt.Close()

	res, capErr := rt.CaptureLiveAV(contract.ParseChannelID(*channel), *outDir, dur, *fps)
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.capture-av", res, capErr)
}

func runDevRunTask(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dev run-task", flag.ContinueOnError)
	entry := fs.String("entry", "", "pipeline entry node name")
	foreground := fs.Bool("front", false, "use the foreground Win32 controller")
	locale := fs.String("locale", "zh_cn", "locale resource overlay (zh_cn | en_us)")
	channel := fs.String("channel", "official_cn", "channel ID")
	overrideRaw := fs.String("override", "", "inline pipeline_override JSON")
	overrideFile := fs.String("override-file", "", "path to pipeline_override JSON file")
	timeoutStr := fs.String("timeout", "180s", "task timeout duration")
	snapPath := fs.String("snap", "", "optional final screenshot PNG path")
	userDir := fs.String("user-dir", "", "optional PI_USER_DATA_DIR override")
	asJSON := fs.Bool("json", false, "output JSON envelope")
	if err := fs.Parse(args); err != nil {
		return contract.ExitUsage
	}
	if *entry == "" {
		return emitResult(stderr, *asJSON, "dev.run-task", nil, contract.NewFault(contract.ErrConfigInvalid, "missing --entry <pipeline_node>"))
	}
	timeout, err := time.ParseDuration(*timeoutStr)
	if err != nil || timeout <= 0 {
		return emitResult(stderr, *asJSON, "dev.run-task", nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("invalid --timeout %q", *timeoutStr)))
	}
	overrideJSON := *overrideRaw
	if *overrideFile != "" {
		data, rErr := os.ReadFile(*overrideFile)
		if rErr != nil {
			return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.run-task", nil, contract.WrapFault(contract.ErrConfigInvalid, "read override file", rErr))
		}
		overrideJSON = string(data)
	}
	rt, err := host.NewRuntime("", *userDir)
	if err != nil {
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.run-task", nil, err)
	}
	defer rt.Close()

	res, runErr := rt.RunLiveTask(host.LiveTaskRequest{
		Entry:        *entry,
		Foreground:   *foreground,
		Locale:       *locale,
		Channel:      contract.ParseChannelID(*channel),
		OverrideJSON: overrideJSON,
		Timeout:      timeout,
		SnapPath:     *snapPath,
	})
	return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "dev.run-task", res, runErr)
}

func tailFileLines(path string, limit int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var all []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		all = append(all, sc.Text())
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all
}
