"""MaaSilverPalace 仓库统一校验入口。"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
from concurrent.futures import Future, ThreadPoolExecutor, as_completed
from dataclasses import dataclass
from pathlib import Path
from time import perf_counter
from typing import Literal, Protocol, cast, get_args

from jsonschema import SchemaError, ValidationError, validators

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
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


class _SchemaValidator(Protocol):
    def validate(self, instance: object) -> None: ...


@dataclass(frozen=True, slots=True)
class CheckResult:
    name: str
    exit_code: int
    seconds: float
    output: str = ""

    def to_dict(self, *, verbose: bool) -> dict[str, object]:
        row: dict[str, object] = {
            "name": self.name,
            "exit_code": self.exit_code,
            "seconds": round(self.seconds, 3),
        }
        if self.output and (verbose or self.exit_code != 0):
            row["output"] = self.output
        return row


def _toolchain_env(root: Path) -> dict[str, str]:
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


def _find_tool(name: str, env: dict[str, str]) -> str:
    found = shutil.which(name, path=env.get("PATH"))
    return found if found else name


def run_cmd(
    name: str, args: list[str], cwd: Path = ROOT, *, env: dict[str, str] | None = None
) -> CheckResult:
    started = perf_counter()
    merged_env = {**_toolchain_env(cwd), **(env or {})}
    resolved_args = [_find_tool(args[0], merged_env), *args[1:]]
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


def _load_schema(path: Path) -> dict[str, object]:
    return cast("dict[str, object]", json.loads(path.read_text(encoding="utf-8")))


def _compile_validator(schema: dict[str, object]) -> _SchemaValidator:
    cls = validators.validator_for(schema)
    cls.check_schema(schema)
    return cast("_SchemaValidator", cls(schema))


def _validate_doc(
    doc: object,
    validator: _SchemaValidator,
    label: str,
    errors: list[str],
) -> None:
    try:
        validator.validate(doc)
    except ValidationError as exc:
        errors.append(f"{label}: {exc.message}")


def _reassemble_combat_stages(combat_dir: Path) -> dict[str, object] | None:
    meta_path = combat_dir / "meta_and_categories.json"
    stages_dir = combat_dir / "stages"
    if not meta_path.is_file() or not stages_dir.is_dir():
        return None
    merged = cast("dict[str, object]", json.loads(meta_path.read_text(encoding="utf-8")))
    stages: list[object] = []
    for shard in sorted(stages_dir.glob("*.json")):
        part = json.loads(shard.read_text(encoding="utf-8"))
        if isinstance(part, dict) and isinstance(part.get("stages"), list):
            stages.extend(part["stages"])
        elif isinstance(part, list):
            stages.extend(part)
    merged["stages"] = stages
    return merged


def _reassemble_dict_shards(shard_dir: Path) -> dict[str, object] | None:
    if not shard_dir.is_dir():
        return None
    merged: dict[str, object] = {}
    for shard in sorted(shard_dir.glob("*.json")):
        part = json.loads(shard.read_text(encoding="utf-8"))
        if isinstance(part, dict):
            merged.update(part)
    return merged


def _reassemble_informants(inf_dir: Path) -> dict[str, object] | None:
    if not inf_dir.is_dir():
        return None
    schema_version: object = 1
    schema_ref: object = None
    items: list[object] = []
    for shard in sorted(inf_dir.glob("*.json")):
        part = json.loads(shard.read_text(encoding="utf-8"))
        if isinstance(part, dict):
            if "schema_version" in part:
                schema_version = part["schema_version"]
            if "$schema" in part and schema_ref is None:
                schema_ref = part["$schema"]
            if isinstance(part.get("informants"), list):
                items.extend(part["informants"])
        elif isinstance(part, list):
            items.extend(part)
    doc: dict[str, object] = {"schema_version": schema_version, "informants": items}
    if schema_ref is not None:
        doc["$schema"] = schema_ref
    return doc


def _check_schemas(root: Path) -> CheckResult:
    started = perf_counter()
    errors: list[str] = []
    schema_dir = root / "schemas"
    compiled: dict[str, _SchemaValidator] = {}
    if schema_dir.is_dir():
        for sp in sorted(schema_dir.glob("*.schema.json")):
            try:
                compiled[sp.name] = _compile_validator(_load_schema(sp))
            except (OSError, json.JSONDecodeError, SchemaError) as exc:
                errors.append(f"{sp.relative_to(root).as_posix()}: {exc}")

    checked = 0
    data_dir = root / "data"
    if data_dir.is_dir():
        combat_dir = data_dir / "combat"
        if combat_dir.is_dir() and "stamina_stages.schema.json" in compiled:
            try:
                merged = _reassemble_combat_stages(combat_dir)
                if merged is not None:
                    _validate_doc(merged, compiled["stamina_stages.schema.json"], "data/combat/*", errors)
                    checked += 1
            except (OSError, json.JSONDecodeError) as exc:
                errors.append(f"data/combat/*: {exc}")

        for rel_file, schema_name in (
            ("bounties/layout.json", "bounties.schema.json"),
            ("hilbert/layout.json", "hilbert.schema.json"),
            ("coffeehouse/ui_layout.json", "coffeehouse_layout.schema.json"),
            ("newspaper/layout.json", "newspaper.schema.json"),
            ("gifting/layout.json", "gifting.schema.json"),
            ("milestones/layout.json", "milestones.schema.json"),
            ("tradeport/layout.json", "tradeport.schema.json"),
            ("prologue/layout.json", "prologue.schema.json"),
            ("locales/terms.json", "locale_terms.schema.json"),
            ("combat/profiles/archetypes.json", "combat_profiles.schema.json"),
            ("characters/profiles.json", "character_profiles.schema.json"),
        ):
            fp = data_dir / rel_file
            if fp.is_file() and schema_name in compiled:
                try:
                    doc = json.loads(fp.read_text(encoding="utf-8"))
                    _validate_doc(doc, compiled[schema_name], f"data/{rel_file}", errors)
                    checked += 1
                except (OSError, json.JSONDecodeError) as exc:
                    errors.append(f"data/{rel_file}: {exc}")

        sg_dir = data_dir / "scarlet_gambit"
        if sg_dir.is_dir():
            for jf in sorted(sg_dir.glob("*.json")):
                sname = f"{jf.stem}.schema.json"
                if sname not in compiled:
                    continue
                try:
                    doc = json.loads(jf.read_text(encoding="utf-8"))
                    _validate_doc(doc, compiled[sname], jf.relative_to(root).as_posix(), errors)
                    checked += 1
                except (OSError, json.JSONDecodeError) as exc:
                    errors.append(f"{jf.relative_to(root).as_posix()}: {exc}")
            for sub_name, loader in (
                ("ui_layout", _reassemble_dict_shards),
                ("informants", _reassemble_informants),
            ):
                sname = f"{sub_name}.schema.json"
                if sname not in compiled:
                    continue
                try:
                    merged = loader(sg_dir / sub_name)
                    if merged is not None:
                        _validate_doc(merged, compiled[sname], f"data/scarlet_gambit/{sub_name}/*", errors)
                        checked += 1
                except (OSError, json.JSONDecodeError) as exc:
                    errors.append(f"data/scarlet_gambit/{sub_name}/*: {exc}")

    summary = (
        "\n".join(errors) if errors else f"{len(compiled)} schemas loaded, {checked} dataset/pipeline checks."
    )
    return CheckResult("schemas/validate", 1 if errors else 0, perf_counter() - started, summary)


def _check_pipelines(root: Path) -> CheckResult:
    from tools.validate_schema import load_jsonc

    started = perf_counter()
    asset_res = root / "assets" / "resource"
    asset_adb = root / "assets" / "resource_adb"
    base_pipes = (
        sorted((asset_res / "base" / "pipeline").rglob("*.json"))
        if (asset_res / "base" / "pipeline").is_dir()
        else []
    )
    adb_pipes = [
        *(
            sorted((asset_res / "en_us" / "pipeline").rglob("*.json"))
            if (asset_res / "en_us" / "pipeline").is_dir()
            else []
        ),
        *(sorted((asset_adb / "pipeline").rglob("*.json")) if (asset_adb / "pipeline").is_dir() else []),
    ]
    pipes = [*base_pipes, *adb_pipes]
    all_nodes: set[str] = set()
    parsed: list[tuple[Path, dict[str, object], bool]] = []
    errors: list[str] = []
    for pf in base_pipes:
        try:
            doc = load_jsonc(pf)
        except (OSError, ValueError, json.JSONDecodeError) as exc:
            errors.append(f"{pf.relative_to(root).as_posix()}: {exc}")
            continue
        if isinstance(doc, dict):
            parsed.append((pf, cast("dict[str, object]", doc), False))
            all_nodes.update(k for k in doc if not k.startswith("$"))
    for pf in adb_pipes:
        try:
            doc = load_jsonc(pf)
        except (OSError, ValueError, json.JSONDecodeError) as exc:
            errors.append(f"{pf.relative_to(root).as_posix()}: {exc}")
            continue
        if isinstance(doc, dict):
            parsed.append((pf, cast("dict[str, object]", doc), True))
            # Overlay nodes patch existing base nodes; verify each target exists in base.
            for k in doc:
                if not k.startswith("$") and k not in all_nodes:
                    errors.append(
                        f"{pf.relative_to(root).as_posix()}: overlay node '{k}' missing in assets/resource"
                    )
    for pf, doc, _is_overlay in parsed:
        rel = pf.relative_to(root).as_posix()
        for nname, ndata in doc.items():
            if nname.startswith("$") or not isinstance(ndata, dict):
                continue
            seen_routes: dict[str, str] = {}
            for field in ("next", "on_error"):
                raw = ndata.get(field)
                items = raw if isinstance(raw, list) else ([raw] if raw is not None else [])
                for item in items:
                    target = (
                        item
                        if isinstance(item, str)
                        else (item.get("name") if isinstance(item, dict) else None)
                    )
                    if not isinstance(target, str):
                        continue
                    clean_target = target
                    while clean_target.startswith("[JumpBack]"):
                        clean_target = clean_target[len("[JumpBack]") :]
                    if clean_target in seen_routes:
                        errors.append(
                            f"{rel}:{nname}.{field} -> duplicate route '{clean_target}' (already in {seen_routes[clean_target]})"
                        )
                    else:
                        seen_routes[clean_target] = field
                    if clean_target.startswith("[Anchor]"):
                        continue
                    if clean_target not in all_nodes:
                        errors.append(f"{rel}:{nname}.{field} -> missing node '{clean_target}'")
    summary = (
        "\n".join(errors) if errors else f"{len(pipes)} pipeline files, {len(all_nodes)} nodes, 0 dangling."
    )
    return CheckResult("pipelines/dag", 1 if errors else 0, perf_counter() - started, summary)


def _check_gofmt(root: Path) -> CheckResult:
    res = run_cmd("lint/gofmt", ["gofmt", "-l", "cmd", "internal", "tools", "tests"], cwd=root)
    if res.exit_code == 0 and res.output:
        return CheckResult("lint/gofmt", 1, res.seconds, f"Unformatted Go files:\n{res.output}")
    return res


def _run_parallel_cmds(
    specs: list[tuple[str, list[str], dict[str, str] | None]],
    root: Path,
    *,
    max_workers: int = 4,
) -> list[CheckResult]:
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


def _check_cross_builds(root: Path) -> list[CheckResult]:
    targets = (
        ("linux", "amd64", ""),
        ("windows", "amd64", ".exe"),
        ("darwin", "arm64", ""),
    )
    with tempfile.TemporaryDirectory(prefix="maasp-build-") as tmp:
        tmp_dir = Path(tmp)
        specs: list[tuple[str, list[str], dict[str, str] | None]] = []
        for goos, goarch, ext in targets:
            out_maasp = tmp_dir / f"maasp-{goos}-{goarch}{ext}"
            out_launcher = tmp_dir / f"launcher-{goos}-{goarch}{ext}"
            env = {"GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"}
            specs.append(
                (
                    f"build/maasp-{goos}-{goarch}",
                    ["go", "build", "-trimpath", "-o", str(out_maasp), "./cmd/maasp"],
                    env,
                )
            )
            specs.append(
                (
                    f"build/launcher-{goos}-{goarch}",
                    ["go", "build", "-trimpath", "-o", str(out_launcher), "./cmd/launcher"],
                    env,
                )
            )
        return _run_parallel_cmds(specs, root, max_workers=4)


def run_scope(scope: Scope, *, root: Path = ROOT) -> list[CheckResult]:
    py = sys.executable
    if scope == "contracts":
        return _run_parallel_cmds(
            [
                ("contracts/piv2-schema", [py, "tools/validate_schema.py", "--quiet"], None),
                ("contracts/changelog", [py, "scripts/render_release_notes.py", "--check-changelog"], None),
            ],
            root,
            max_workers=2,
        )
    if scope == "archgate":
        return [run_cmd("archgate/ag", ["go", "run", "./tools/archgate"], cwd=root)]
    if scope == "schemas":
        return [_check_schemas(root)]
    if scope == "pipelines":
        return [_check_pipelines(root)]
    if scope == "lint":
        specs: list[tuple[str, list[str], dict[str, str] | None]] = [
            ("lint/go-vet", ["go", "vet", "./..."], None),
            ("lint/ruff-check", [py, "-m", "ruff", "check", "scripts"], None),
            ("lint/ruff-format", [py, "-m", "ruff", "format", "--check", "scripts"], None),
            ("lint/basedpyright", [py, "-m", "basedpyright", "scripts"], None),
        ]
        env = _toolchain_env(root)
        has_golangci = bool(shutil.which("golangci-lint", path=env.get("PATH")))

        def _run_golangci_seq() -> list[CheckResult]:
            if not has_golangci:
                return [
                    CheckResult(
                        "lint/golangci-skipped",
                        0,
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

        with ThreadPoolExecutor(max_workers=4) as pool:
            fmt_fut = pool.submit(_check_gofmt, root)
            golangci_fut = pool.submit(_run_golangci_seq)
            cmd_futs: dict[Future[CheckResult], int] = {
                pool.submit(run_cmd, name, args, cwd=root, env=cmd_env): idx
                for idx, (name, args, cmd_env) in enumerate(specs)
            }
            ordered: list[CheckResult | None] = [None] * len(specs)
            for fut in as_completed(cmd_futs):
                ordered[cmd_futs[fut]] = fut.result()
            return [fmt_fut.result(), *(r for r in ordered if r is not None), *golangci_fut.result()]
    if scope == "build":
        out = _check_cross_builds(root)
        if (root / "scripts" / "build_sp_native.py").is_file():
            with tempfile.TemporaryDirectory(prefix="maasp-native-") as ntmp:
                out.append(
                    run_cmd(
                        "build/sp-native", [py, "scripts/build_sp_native.py", "--out-dir", ntmp], cwd=root
                    )
                )
        return out
    if scope in ("tests-fast", "tests"):
        pre: list[CheckResult] = []
        native_dir = root / "native" / "build"
        has_lib = any(
            (native_dir / name).is_file()
            for name in ("sp_native.dll", "libsp_native.so", "libsp_native.dylib")
        )
        if not has_lib and (root / "scripts" / "build_sp_native.py").is_file():
            built_res = run_cmd("build/sp-native-pretest", [py, "scripts/build_sp_native.py"], cwd=root)
            pre.append(built_res)
            if built_res.exit_code != 0:
                return pre
        if scope == "tests-fast":
            return [
                *pre,
                run_cmd(
                    "tests/go-test-short",
                    ["go", "test", "-short", "./..."],
                    cwd=root,
                    env={"MAASP_DISABLE_OS_INPUT": "1"},
                ),
            ]
        return [
            *pre,
            run_cmd(
                "tests/go-test",
                ["go", "test", "-count=1", "./..."],
                cwd=root,
                env={"MAASP_DISABLE_OS_INPUT": "1"},
            ),
        ]
    return []


def _expand_scopes(raw_scopes: list[str]) -> tuple[list[Scope], list[str]]:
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


def main(argv: list[str] | None = None) -> int:
    epilog = """分层校验档位（按修改范围选择，兼顾速度与覆盖率）：
  --fast  (别名: fast, 目标 < 5s)
      日常改 Pipeline JSON / interface.json / 配置 / 资源后的极速检查
      包含: contracts + schemas + pipelines
  --dev   (别名: dev, 目标 ~15-25s)
      日常 Go / Python / 多文件开发期静态校验与快速单元测试
      包含: contracts + archgate + schemas + pipelines + lint + tests-fast
  --final (别名: final / full)
      PR 合入或发版前全仓终态验收（含 C++ MaaFramework 6.0 / ONNX 集成测试与三平台交叉编译）
      包含: contracts + archgate + schemas + pipelines + lint + build + tests

单项 SCOPE 说明：
  contracts   tools/validate_schema.py (PIv2 & Pipeline Schema) + CHANGELOG 契约校验
  archgate    五层架构单向依赖与句柄安全护栏
  schemas     data/* 与全部 Pipeline JSON Schema 校验
  pipelines   全量 Pipeline next / on_error 引用 DAG 悬空检测
  lint        gofmt / go vet / golangci-lint / ruff / basedpyright
  build       Linux / Windows / macOS 三平台交叉编译校验
  tests-fast  go test -short ./...（跳过耗时 C++ MaaFramework 引擎与 ONNX 集成测试）
  tests       go test -count=1 ./...（全量单元 + 实机 C++ MaaFramework 6.0 / ONNX 集成测试）

常用示例：
  uv run python scripts/verify_repo.py --fast
  uv run python scripts/verify_repo.py --dev
  uv run python scripts/verify_repo.py --final
  uv run python scripts/verify_repo.py schemas pipelines
"""
    parser = argparse.ArgumentParser(
        description="MaaSilverPalace 分层校验入口（支持 --fast / --dev / --final 三档及单项 scope）。",
        epilog=epilog,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "scopes",
        nargs="*",
        metavar="SCOPE",
        help="可选档位别名 (fast/dev/final/full) 或单项 scope (" + ", ".join(SCOPES) + ")",
    )
    tier_group = parser.add_mutually_exclusive_group()
    tier_group.add_argument(
        "--fast",
        action="store_true",
        help="极速校验 (< 5s)：contracts + schemas + pipelines",
    )
    tier_group.add_argument(
        "--dev",
        action="store_true",
        help="开发期校验 (~15-25s)：静态全检 + lint + go test -short",
    )
    tier_group.add_argument(
        "--final",
        action="store_true",
        help="终态全量验收：含三平台交叉编译与完整 C++ MaaFramework 6.0 集成测试",
    )
    parser.add_argument("--root", type=Path, default=ROOT, help="指定仓库根目录（默认为当前仓库）")
    parser.add_argument("--jobs", type=int, default=4, help="并发执行 scope 的最大线程数（默认 4）")
    parser.add_argument("--json", action="store_true", dest="as_json", help="以 JSON 格式输出结果")
    parser.add_argument("--verbose", action="store_true", help="通过项也输出详细日志")
    args = parser.parse_args(argv)

    if (args.fast or args.dev or args.final) and args.scopes:
        parser.error("Cannot combine --fast/--dev/--final with positional scopes.")

    selected: list[Scope]
    if args.fast:
        selected = [cast("Scope", s) for s in FAST_SCOPES]
    elif args.dev:
        selected = [cast("Scope", s) for s in DEV_SCOPES]
    elif args.final:
        selected = [cast("Scope", s) for s in FINAL_SCOPES]
    elif args.scopes:
        selected, bad = _expand_scopes(args.scopes)
        if bad:
            parser.error(f"Unknown scope(s): {', '.join(bad)}")
    else:
        selected = [cast("Scope", s) for s in FINAL_SCOPES]

    root = args.root.resolve()
    started = perf_counter()
    schedule_priority: dict[Scope, int] = {
        "build": 0,
        "lint": 1,
        "archgate": 2,
        "schemas": 3,
        "contracts": 4,
        "pipelines": 5,
        "tests-fast": 6,
        "tests": 7,
    }
    phase1: list[Scope] = sorted(
        [s for s in selected if s != "tests" and s != "tests-fast"],
        key=lambda s: schedule_priority[s],
    )
    phase2: list[Scope] = sorted(
        [s for s in selected if s == "tests" or s == "tests-fast"],
        key=lambda s: schedule_priority[s],
    )
    by_scope: dict[Scope, list[CheckResult]] = {}
    if phase1:
        with ThreadPoolExecutor(max_workers=max(1, min(int(args.jobs), len(phase1)))) as pool:
            futs: dict[Future[list[CheckResult]], Scope] = {
                pool.submit(run_scope, s, root=root): s for s in phase1
            }
            for fut in as_completed(futs):
                by_scope[futs[fut]] = fut.result()
    for s in phase2:
        res_list = run_scope(s, root=root)
        if "build" in by_scope:
            res_list = [r for r in res_list if r.name != "build/sp-native"]
        by_scope[s] = res_list

    results = [r for s in selected for r in by_scope[s]]
    ok = all(r.exit_code == 0 for r in results)
    elapsed = round(perf_counter() - started, 3)

    if args.as_json:
        print(
            json.dumps(
                {
                    "ok": ok,
                    "seconds": elapsed,
                    "scopes": selected,
                    "checks": [r.to_dict(verbose=bool(args.verbose)) for r in results],
                },
                indent=2,
            )
        )
    else:
        for r in results:
            print(f"{'FAIL' if r.exit_code else 'PASS'} {r.name} ({r.seconds:.2f}s)")
            if r.output and (r.exit_code != 0 or args.verbose):
                print(r.output)
        print(f"{'All checks passed' if ok else 'Verification failed'} in {elapsed:.2f}s.")
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
