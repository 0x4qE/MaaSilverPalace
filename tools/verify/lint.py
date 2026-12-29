"""Go / Python 静态分析、格式检查、死代码检测与脚本模块化体量护栏。"""

from __future__ import annotations

import shutil
import subprocess
import sys
from concurrent.futures import Future, ThreadPoolExecutor, as_completed
from pathlib import Path
from time import perf_counter

from tools.verify.runner import CheckResult, CmdSpec, is_ci, run_cmd, toolchain_env

_MAX_ENTRY_LINES = 160
_MAX_MODULE_LINES = 260


def _check_gofmt(root: Path) -> CheckResult:
    res = run_cmd("lint/gofmt", ["gofmt", "-l", "cmd", "internal", "tools", "tests"], cwd=root)
    if res.exit_code == 0 and res.output:
        return CheckResult("lint/gofmt", 1, res.seconds, f"Unformatted Go files:\n{res.output}")
    return res


def _check_go_mod_tidy(root: Path) -> CheckResult:
    """校验 go.mod / go.sum 是否与当前代码依赖完全一致（忽略 stderr 模块下载提示）。"""
    started = perf_counter()
    env = toolchain_env(root)
    try:
        proc = subprocess.run(
            [shutil.which("go", path=env.get("PATH")) or "go", "mod", "tidy", "-diff"],
            cwd=root,
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
    except OSError as exc:
        return CheckResult("lint/go-mod-tidy", 1, perf_counter() - started, str(exc))
    diff_out = proc.stdout.strip()
    if proc.returncode != 0 or diff_out:
        detail = diff_out or proc.stderr.strip() or "go.mod / go.sum 与代码不一致，请运行 go mod tidy。"
        return CheckResult("lint/go-mod-tidy", 1, perf_counter() - started, detail)
    return CheckResult("lint/go-mod-tidy", 0, perf_counter() - started, "")


def _check_deadcode(root: Path, env: dict[str, str]) -> CheckResult:
    """检测 Go 全仓不可达函数（含测试入口）；存在输出即失败。"""
    if not shutil.which("deadcode", path=env.get("PATH")):
        msg = (
            "deadcode 未安装，已跳过本地死代码检查"
            "（可执行 go install golang.org/x/tools/cmd/deadcode@latest；CI 会强制执行）。"
        )
        return CheckResult("lint/deadcode", 1 if is_ci() else 0, 0.0, msg)
    res = run_cmd("lint/deadcode", ["deadcode", "-test", "./..."], cwd=root, env=env)
    if res.exit_code == 0 and res.output:
        return CheckResult("lint/deadcode", 1, res.seconds, f"Unreachable Go functions:\n{res.output}")
    return res


def _check_python_modularity(root: Path) -> CheckResult:
    """防止校验入口与子模块再次膨胀成巨石脚本。"""
    started = perf_counter()
    errors: list[str] = []
    entry = root / "scripts" / "verify_repo.py"
    if entry.is_file():
        lines = len(entry.read_text(encoding="utf-8").splitlines())
        if lines > _MAX_ENTRY_LINES:
            errors.append(f"scripts/verify_repo.py 共 {lines} 行，超过薄入口上限 {_MAX_ENTRY_LINES} 行")
    verify_dir = root / "tools" / "verify"
    module_count = 0
    if verify_dir.is_dir():
        for py_file in sorted(verify_dir.glob("*.py")):
            module_count += 1
            lines = len(py_file.read_text(encoding="utf-8").splitlines())
            if lines > _MAX_MODULE_LINES:
                rel = py_file.relative_to(root).as_posix()
                errors.append(f"{rel} 共 {lines} 行，超过单模块上限 {_MAX_MODULE_LINES} 行")
    summary = (
        "\n".join(errors)
        if errors
        else f"verify_repo.py (<= {_MAX_ENTRY_LINES}L) + {module_count} tools/verify modules (<= {_MAX_MODULE_LINES}L)."
    )
    return CheckResult("lint/python-modularity", 1 if errors else 0, perf_counter() - started, summary)


def _run_golangci_seq(root: Path, has_golangci: bool) -> list[CheckResult]:
    if not has_golangci:
        return [
            CheckResult(
                "lint/golangci-skipped",
                1 if is_ci() else 0,
                0.0,
                "golangci-lint 未安装，已跳过本地静态检查（CI 会强制执行 linux/windows 双目标 golangci-lint）。",
            )
        ]
    return [
        run_cmd(
            "lint/golangci-linux",
            ["golangci-lint", "run", "./..."],
            cwd=root,
            env={"GOOS": "linux", "GOARCH": "amd64"},
        ),
        run_cmd(
            "lint/golangci-windows",
            ["golangci-lint", "run", "./..."],
            cwd=root,
            env={"GOOS": "windows", "GOARCH": "amd64"},
        ),
    ]


def run_lint(root: Path) -> list[CheckResult]:
    """并发运行 Go 与 Python 静态检查套件。"""
    py = sys.executable
    py_targets = ["scripts", "tools/verify"]
    specs: list[CmdSpec] = [
        ("lint/go-vet", ["go", "vet", "./..."], None),
        ("lint/ruff-check", [py, "-m", "ruff", "check", *py_targets], None),
        ("lint/ruff-format", [py, "-m", "ruff", "format", "--check", *py_targets], None),
        ("lint/basedpyright", [py, "-m", "basedpyright", *py_targets], None),
    ]
    env = toolchain_env(root)
    has_golangci = bool(shutil.which("golangci-lint", path=env.get("PATH")))

    with ThreadPoolExecutor(max_workers=6) as pool:
        fmt_fut = pool.submit(_check_gofmt, root)
        tidy_fut = pool.submit(_check_go_mod_tidy, root)
        mod_fut = pool.submit(_check_python_modularity, root)
        dead_fut = pool.submit(_check_deadcode, root, env)
        golangci_fut = pool.submit(_run_golangci_seq, root, has_golangci)
        cmd_futs: dict[Future[CheckResult], int] = {
            pool.submit(run_cmd, name, args, root, env=cmd_env): idx
            for idx, (name, args, cmd_env) in enumerate(specs)
        }
        ordered: list[CheckResult | None] = [None] * len(specs)
        for fut in as_completed(cmd_futs):
            ordered[cmd_futs[fut]] = fut.result()
        return [
            fmt_fut.result(),
            tidy_fut.result(),
            mod_fut.result(),
            *(r for r in ordered if r is not None),
            dead_fut.result(),
            *golangci_fut.result(),
        ]
