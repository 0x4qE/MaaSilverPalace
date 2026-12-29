package launcher

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// 启动器退出码约定。
const (
	ExitReady          = 0
	ExitBootstrapError = 1
	ExitMissingRuntime = 3
)

// Options 封装启动器命令行选项。
type Options struct {
	AppDir    string
	CheckOnly bool
	Repair    bool
	NoMirror  bool
	NoLaunch  bool
}

// Run 执行启动器完整生命周期：检查就绪度、按需引导补齐组件并拉起 MXU 界面。
func Run(opts Options, extraArgs []string, stdout, stderr io.Writer) int {
	vt := initConsole()
	interactive := isInteractiveStdin()
	root := ResolveAppRoot(opts.AppDir)
	ready, missing := CheckRuntimeReady(root)
	if opts.CheckOnly {
		if ready {
			_, _ = fmt.Fprintln(stdout, "runtime ready")
			return ExitReady
		}
		_, _ = fmt.Fprintf(stderr, "runtime incomplete: %s\n", strings.Join(missing, ", "))
		return ExitMissingRuntime
	}

	if !ready || opts.Repair {
		ui := NewBootstrapUI(root, stdout, vt, interactive)
		err := BootstrapWithUI(root, opts.NoMirror, ui)
		if err != nil {
			failedStage := StageCheck
			if se, ok := errors.AsType[*StageError](err); ok {
				failedStage = se.Stage
			}
			ui.PrintFailure(failedStage, err)
			ui.Close()
			ui.WaitBeforeClose(opts.NoLaunch)
			return ExitBootstrapError
		}
		ui.Close()
	}

	if opts.NoLaunch {
		return ExitReady
	}
	if err := launchMXU(root, extraArgs); err != nil {
		_, _ = fmt.Fprintf(stderr, "launch MXU failed: %v\n", err)
		return ExitBootstrapError
	}
	return ExitReady
}

func launchMXU(root string, extraArgs []string) error {
	mxu := findMXUBinary(root)
	if mxu == "" {
		return errors.New("MXU GUI executable not found")
	}
	cmd := exec.Command(mxu, extraArgs...)
	cmd.Dir = root
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
