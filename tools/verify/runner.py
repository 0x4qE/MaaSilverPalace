"""子进程执行、工具链环境组装与并发调度基础设施。"""

from __future__ import annotations

import os
import shutil
import subprocess
from concurrent.futures import Future, ThreadPoolExecutor, as_completed
from dataclasses import dataclass
from pathlib import Path
from time import perf_counter
from typing import Literal, cast, get_args

ROOT = Path(__file__).resolve().parents[2]

Scope = Literal[
    "contracts",
    "archgate",
    "schemas",
    "pipelines",
    "lint",
    "build",
    "tests-fast",
    "tests",
]
SCOPES = cast("tuple[Scope, ...]", get_args(Scope))
FAST_SCOPES: tuple[Scope, ...] = ("contracts", "schemas", "pipelines")
DEV_SCOPES: tuple[Scope, ...] = (
    "contracts",
    "archgate",
    "schemas",
    "pipelines",
    "lint",
    "tests-fast",
)
FINAL_SCOPES: tuple[Scope, ...] = (
    "contracts",
    "archgate",
    "schemas",
    "pipelines",
    "lint",
    "build",
    "tests",
)
TIER_ALIASES: dict[str, tuple[Scope, ...]] = {
    "fast": FAST_SCOPES,
    "dev": DEV_SCOPES,
    "final": FINAL_SCOPES,
    "full": FINAL_SCOPES,
}

CmdSpec = tuple[str, list[str], dict[str, str] | None]


@dataclass(frozen=True, slots=True)
class CheckResult:
    """单项校验结果载体。"""

    name: str
    exit_code: int
    seconds: float
    output: str = ""

    def to_dict(self, *, verbose: bool) -> dict[str, object]:
        """转换为 JSON 报告字典。"""
        row: dict[str, object] = {
            "name": self.name,
            "exit_code": self.exit_code,
            "seconds": round(self.seconds, 3),
        }
        if self.output and (verbose or self.exit_code != 0):
            row["output"] = self.output
        return row


def is_ci() -> bool:
    """判断当前是否处于 CI 环境。"""
    return os.environ.get("CI", "").lower() in {"1", "true", "yes"}


def toolchain_env(root: Path) -> dict[str, str]:
    """构造带本地 Go 工具链与 MaaFramework 运行库路径的环境变量。"""
    env = {**os.environ, "PYTHONUTF8": "1", "CGO_ENABLED": "0"}
    candidates = [
        root / ".toolchains" / "go" / "bin",
        root.parent / ".toolchains" / "go" / "bin",
    ]
    path_parts = [str(p) for p in candidates if p.is_dir()]
    if path_parts:
        env["PATH"] = os.pathsep.join([*path_parts, env.get("PATH", "")])
    if not env.get("MAAFW_BINARY_PATH"):
        for maafw_dir in (
            root / ".toolchains" / "maafw-linux-x86_64",
            root.parent / ".toolchains" / "maafw-linux-x86_64",
            root / "install" / "maafw",
        ):
            if maafw_dir.is_dir():
                env["MAAFW_BINARY_PATH"] = str(maafw_dir)
                break
    return env


def find_tool(name: str, env: dict[str, str]) -> str:
    """按给定环境变量 PATH 解析可执行文件绝对路径。"""
    found = shutil.which(name, path=env.get("PATH"))
    return found if found else name


def run_cmd(
    name: str,
    args: list[str],
    cwd: Path = ROOT,
    *,
    env: dict[str, str] | None = None,
) -> CheckResult:
    """执行外部命令并收集退出码、耗时与合并输出。"""
    started = perf_counter()
    merged_env = {**toolchain_env(cwd), **(env or {})}
    resolved_args = [find_tool(args[0], merged_env), *args[1:]]
    try:
        proc = subprocess.run(
            resolved_args,
            cwd=cwd,
            env=merged_env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
    except OSError as exc:
        return CheckResult(name, 1, perf_counter() - started, str(exc))
    return CheckResult(name, proc.returncode, perf_counter() - started, proc.stdout.strip())


def run_parallel_cmds(
    specs: list[CmdSpec],
    root: Path,
    *,
    max_workers: int = 4,
) -> list[CheckResult]:
    """按输入顺序并发执行一组外部命令。"""
    if len(specs) <= 1:
        return [run_cmd(name, args, cwd=root, env=env) for name, args, env in specs]
    ordered: list[CheckResult | None] = [None] * len(specs)
    with ThreadPoolExecutor(max_workers=max(1, min(max_workers, len(specs)))) as pool:
        futs: dict[Future[CheckResult], int] = {
            pool.submit(run_cmd, name, args, cwd=root, env=env): idx
            for idx, (name, args, env) in enumerate(specs)
        }
        for fut in as_completed(futs):
            ordered[futs[fut]] = fut.result()
    return [r for r in ordered if r is not None]


def expand_scopes(raw_scopes: list[str]) -> tuple[list[Scope], list[str]]:
    """展开档位别名与单项 scope，并收集未知参数。"""
    expanded: list[Scope] = []
    unknown: list[str] = []
    for token in raw_scopes:
        if token in TIER_ALIASES:
            expanded.extend(TIER_ALIASES[token])
        elif token in SCOPES:
            expanded.append(cast("Scope", token))
        else:
            unknown.append(token)
    return list(dict.fromkeys(expanded)), unknown
