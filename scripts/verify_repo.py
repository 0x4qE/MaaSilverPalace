"""MaaSilverPalace 仓库统一校验入口。"""

from __future__ import annotations

import argparse
import io
import json
import sys
from concurrent.futures import Future, ThreadPoolExecutor, as_completed
from pathlib import Path
from time import perf_counter
from typing import cast

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from tools.verify import (  # noqa: E402
    DEV_SCOPES,
    FAST_SCOPES,
    FINAL_SCOPES,
    SCOPES,
    CheckResult,
    Scope,
    expand_scopes,
    run_scope,
)

_SCHEDULE_PRIORITY: dict[Scope, int] = {
    "build": 0,
    "lint": 1,
    "archgate": 2,
    "schemas": 3,
    "contracts": 4,
    "pipelines": 5,
    "tests-fast": 6,
    "tests": 7,
}

_EPILOG = """分层校验档位：
  --fast  (fast)       日常改 Pipeline / interface / 资源：contracts + schemas + pipelines
  --dev   (dev)        开发期静态全检与快速单测：+ archgate + lint + tests-fast
  --final (final/full) 发版与合入前全仓终态验收：+ build + tests（含 -race 竞态检测）
"""


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="MaaSilverPalace 分层校验入口（支持 --fast / --dev / --final 与单项 scope）。",
        epilog=_EPILOG,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "scopes",
        nargs="*",
        metavar="SCOPE",
        help="可选档位别名 (fast/dev/final/full) 或单项 scope (" + ", ".join(SCOPES) + ")",
    )
    tier_group = parser.add_mutually_exclusive_group()
    tier_group.add_argument("--fast", action="store_true", help="极速校验：contracts + schemas + pipelines")
    tier_group.add_argument("--dev", action="store_true", help="开发期校验：静态全检 + lint + go test -short")
    tier_group.add_argument("--final", action="store_true", help="终态全量验收：含三平台交叉编译与完整测试")
    parser.add_argument("--root", type=Path, default=ROOT, help="指定仓库根目录（默认为当前仓库）")
    parser.add_argument("--jobs", type=int, default=4, help="并发执行 scope 的最大线程数（默认 4）")
    parser.add_argument("--json", action="store_true", dest="as_json", help="以 JSON 格式输出结果")
    parser.add_argument("--verbose", action="store_true", help="通过项也输出详细日志")
    return parser


def _resolve_selected(parser: argparse.ArgumentParser, args: argparse.Namespace) -> list[Scope]:
    if (args.fast or args.dev or args.final) and args.scopes:
        parser.error("Cannot combine --fast/--dev/--final with positional scopes.")
    if args.fast:
        return [cast("Scope", s) for s in FAST_SCOPES]
    if args.dev:
        return [cast("Scope", s) for s in DEV_SCOPES]
    if args.final:
        return [cast("Scope", s) for s in FINAL_SCOPES]
    if args.scopes:
        selected, bad = expand_scopes(args.scopes)
        if bad:
            parser.error(f"Unknown scope(s): {', '.join(bad)}")
        return selected
    return [cast("Scope", s) for s in FINAL_SCOPES]


def main(argv: list[str] | None = None) -> int:
    """解析参数、调度分层校验并输出文本或 JSON 报告。"""
    for stream in (sys.stdout, sys.stderr):
        if isinstance(stream, io.TextIOWrapper):
            stream.reconfigure(encoding="utf-8", errors="replace")
    parser = _build_parser()
    args = parser.parse_args(argv)
    selected = _resolve_selected(parser, args)
    root = args.root.resolve()
    started = perf_counter()

    phase1: list[Scope] = sorted(
        [s for s in selected if s not in ("tests", "tests-fast")],
        key=lambda s: _SCHEDULE_PRIORITY[s],
    )
    phase2: list[Scope] = sorted(
        [s for s in selected if s in ("tests", "tests-fast")],
        key=lambda s: _SCHEDULE_PRIORITY[s],
    )
    by_scope: dict[Scope, list[CheckResult]] = {}

    if phase1:
        with ThreadPoolExecutor(max_workers=max(1, min(int(args.jobs), len(phase1)))) as pool:
            futs: dict[Future[list[CheckResult]], Scope] = {
                pool.submit(run_scope, s, root=root): s for s in phase1
            }
            for fut in as_completed(futs):
                by_scope[futs[fut]] = fut.result()

    for scope in phase2:
        res_list = run_scope(scope, root=root)
        if "build" in by_scope:
            res_list = [r for r in res_list if r.name != "build/sp-native"]
        by_scope[scope] = res_list

    results = [r for s in selected for r in by_scope[s]]
    ok = all(r.exit_code == 0 for r in results)
    elapsed = round(perf_counter() - started, 3)

    if args.as_json:
        payload = {
            "ok": ok,
            "seconds": elapsed,
            "scopes": selected,
            "checks": [r.to_dict(verbose=bool(args.verbose)) for r in results],
        }
        print(json.dumps(payload, indent=2))
    else:
        for r in results:
            print(f"{'FAIL' if r.exit_code else 'PASS'} {r.name} ({r.seconds:.2f}s)")
            if r.output and (r.exit_code != 0 or args.verbose):
                print(r.output)
        print(f"{'All checks passed' if ok else 'Verification failed'} in {elapsed:.2f}s.")
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
