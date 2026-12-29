package main

import (
	"flag"
	"os"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/launcher"
)

func main() {
	var opts launcher.Options
	flag.StringVar(&opts.AppDir, "app-dir", "", "应用根目录（默认取可执行文件所在目录）")
	flag.BoolVar(&opts.CheckOnly, "check", false, "仅检查运行组件是否完整（0 就绪，3 缺失）")
	flag.BoolVar(&opts.Repair, "repair", false, "强制重新校验并修复运行组件")
	flag.BoolVar(&opts.NoMirror, "no-mirror", false, "跳过国内加速镜像，直连 GitHub 官方源")
	flag.BoolVar(&opts.NoLaunch, "no-launch", false, "仅补齐运行环境，不拉起 MXU 界面")
	flag.Parse()

	os.Exit(launcher.Run(opts, flag.Args(), os.Stdout, os.Stderr))
}
