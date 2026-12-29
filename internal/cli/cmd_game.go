package cli

import (
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/host"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// runGameNoun 处理游戏客户端生命周期管理命令（observe、launch、close）。
func runGameNoun(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitResult(stderr, false, "game", nil, contract.NewFault(contract.ErrConfigInvalid, "expected subcommand: observe | launch | close"))
	}
	verb := args[0]
	rest := args[1:]

	rt, err := host.NewRuntime("", "")
	if err != nil {
		return emitResult(stderr, false, "game."+verb, nil, err)
	}
	defer rt.Close()

	switch verb {
	case "observe":
		fs := flag.NewFlagSet("game observe", flag.ContinueOnError)
		channel := fs.String("channel", "official_cn", "client channel (official_cn | bilibili_cn | global)")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		info := platform.InspectClient(rt.Cfg, contract.ParseChannelID(*channel), "")
		return emitResult(stdout, *asJSON, "game.observe", info, nil)

	case "launch":
		fs := flag.NewFlagSet("game launch", flag.ContinueOnError)
		channel := fs.String("channel", "official_cn", "client channel (official_cn | bilibili_cn | global)")
		mode := fs.String("mode", string(platform.LaunchClientOrLaunch), "attach_existing | launch_if_needed | via_launcher")
		dryRun := fs.Bool("dry-run", false, "verify without spawning process")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		info, lErr := platform.LaunchOrAttach(rt.Cfg, contract.ParseChannelID(*channel), platform.LaunchMode(*mode), "", *dryRun)
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "game.launch", info, lErr)

	case "close":
		fs := flag.NewFlagSet("game close", flag.ContinueOnError)
		channel := fs.String("channel", "official_cn", "client channel")
		closeLauncher := fs.Bool("close-launcher", false, "also close game launcher")
		dryRun := fs.Bool("dry-run", false, "dry run")
		asJSON := fs.Bool("json", false, "output JSON envelope")
		if err := fs.Parse(rest); err != nil {
			return contract.ExitUsage
		}
		closed, cErr := platform.CloseClient(rt.Cfg, contract.ParseChannelID(*channel), *closeLauncher, 10*time.Second, *dryRun)
		return emitResult(pickOut(*asJSON, stdout, stderr), *asJSON, "game.close", map[string]any{"closed": closed, "dry_run": *dryRun}, cErr)

	default:
		return emitResult(stderr, false, "game."+verb, nil, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown game subcommand %q", verb)))
	}
}
