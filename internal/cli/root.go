package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
)

var knownNouns = map[string]bool{
	"daily":      true,
	"game":       true,
	"minigame":   true,
	"combat":     true,
	"newspaper":  true,
	"gifting":    true,
	"milestones": true,
	"tradeport":  true,
	"dev":        true,
	"agent":      true,
	"version":    true,
	"help":       true,
}

// Execute 统一分发 maasp 可执行文件的三种运行模式：
//  1. MXU AgentServer 守护进程（`maasp <socket_id>` 或 `maasp agent <socket_id>`）
//  2. MXU PI v2.7+ 启动前任务（`maasp --pretask <TaskName> [option_json]`）
//  3. 独立命令行工具（`maasp <noun> <verb> [flags]`）
func Execute(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return contract.ExitOK
	}

	// 模式 1a：MXU 通过 child_exec 传入单一 <socket_id> 参数拉起 AgentServer。
	if len(args) == 1 && !strings.HasPrefix(args[0], "-") && !knownNouns[args[0]] {
		return runAgentMode(args[0], stderr)
	}
	if args[0] == "agent" {
		if len(args) < 2 {
			return emitResult(stderr, true, "agent", nil, contract.NewFault(contract.ErrConfigInvalid, "usage: maasp agent <socket_id>"))
		}
		return runAgentMode(args[1], stderr)
	}

	// 模式 2：MXU PI v2.7+ pretask（`--pretask <TaskName> [option_json]`）。
	if args[0] == "--pretask" {
		if len(args) < 2 {
			return emitResult(stderr, false, "pretask", nil, contract.NewFault(contract.ErrConfigInvalid, "usage: maasp --pretask <TaskName> [option_json]"))
		}
		optJSON := ""
		if len(args) >= 3 {
			optJSON = args[2]
		}
		rt, err := host.NewRuntime("", "")
		if err != nil {
			return emitResult(stderr, false, "pretask", nil, err)
		}
		defer rt.Close()
		info, pErr := rt.RunPretask(args[1], optJSON)
		return emitResult(stdout, false, "pretask."+args[1], info, pErr)
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return contract.ExitOK
	case "-v", "--version", "version":
		_, _ = fmt.Fprintf(stdout, "maasp %s\n", contract.Build)
		return contract.ExitOK
	case "daily":
		return runDailyNoun(args[1:], stdout, stderr)
	case "game":
		return runGameNoun(args[1:], stdout, stderr)
	case "minigame":
		return runMinigameNoun(args[1:], stdout, stderr)
	case "combat":
		return runCombatNoun(args[1:], stdout, stderr)
	case "newspaper":
		return runNewspaperNoun(args[1:], stdout, stderr)
	case "gifting":
		return runGiftingNoun(args[1:], stdout, stderr)
	case "milestones":
		return runMilestonesNoun(args[1:], stdout, stderr)
	case "tradeport":
		return runTradePortNoun(args[1:], stdout, stderr)
	case "dev":
		return runDevNoun(args[1:], stdout, stderr)
	default:
		return emitResult(stderr, false, args[0], nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown command %q", args[0])))
	}
}

func runAgentMode(socketID string, stderr io.Writer) int {
	rt, err := host.NewRuntime("", "")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "maasp agent init failed: %v\n", err)
		return contract.ExitCodeOf(err)
	}
	defer rt.Close()
	if err := rt.RunAgentServer(socketID); err != nil {
		_, _ = fmt.Fprintf(stderr, "maasp agent error: %v\n", err)
		return contract.ExitCodeOf(err)
	}
	return contract.ExitOK
}

func pickOut(asJSON bool, stdout, stderr io.Writer) io.Writer {
	if asJSON {
		return stdout
	}
	return stderr
}

func emitResult(w io.Writer, asJSON bool, cmdName string, data any, err error) int {
	exitCode := contract.ExitCodeOf(err)
	if asJSON {
		env := contract.Envelope{
			OK:       err == nil,
			Command:  cmdName,
			Build:    contract.Build,
			ExitCode: exitCode,
			Data:     data,
		}
		if err != nil {
			env.Code = contract.CodeOf(err)
			env.Error = err.Error()
		}
		var dataRaw json.RawMessage
		if data != nil {
			if b, mErr := json.Marshal(data); mErr == nil {
				dataRaw = b
			}
		}
		type safeEnvelope struct {
			OK       bool               `json:"ok"`
			Command  string             `json:"command"`
			Build    string             `json:"build"`
			ExitCode int                `json:"exit_code"`
			Code     contract.ErrorCode `json:"code,omitempty"`
			Error    string             `json:"error,omitempty"`
			Data     json.RawMessage    `json:"data,omitempty"`
		}
		sEnv := safeEnvelope{
			OK:       env.OK,
			Command:  env.Command,
			Build:    env.Build,
			ExitCode: env.ExitCode,
			Code:     env.Code,
			Error:    env.Error,
			Data:     dataRaw,
		}
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if encErr := enc.Encode(sEnv); encErr != nil {
			_, _ = fmt.Fprintf(w, "{\"ok\":false,\"error\":%q}\n", encErr.Error())
		}
		return exitCode
	}
	if err != nil {
		_, _ = fmt.Fprintf(w, "error: %v\n", err)
		return exitCode
	}
	raw, mErr := json.MarshalIndent(data, "", "  ")
	if mErr == nil && string(raw) != "null" {
		_, _ = fmt.Fprintf(w, "%s\n", string(raw))
	}
	return exitCode
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, `MaaSilverPalace (maasp %s) — Pure-Go MaaFramework 6.0 Automation Runtime & CLI

Usage:
  maasp <socket_id>                     Start MXU / PI v2 AgentServer IPC daemon
  maasp --pretask LaunchGamePC [json]   Execute PI v2.7+ multi-channel launcher pretask
  maasp daily <run|plan|inspect|init-profile> [flags]
  maasp game <observe|launch|close> [flags]
  maasp minigame <scarlet-gambit|coffeehouse> [flags]
  maasp combat <list|run|bounties|hilbert> [flags]
  maasp <newspaper|gifting|milestones|tradeport> [flags]
  maasp dev <agent-server|diag|snap|capture-av|run-task> [flags]

Exit Codes:
  0  Success
  1  Runtime error
  2  Configuration / usage error
  4  Safety redline or UIPI elevation block
`, contract.Build)
}

func yesNo(v bool) string {
	if v {
		return "Yes"
	}
	return "No"
}
