"""Pipeline DAG、全图可达性、v2 写法规范与模板图片闭环调度。"""

from __future__ import annotations

import json
from pathlib import Path
from time import perf_counter
from typing import cast

from tools.validate_schema import load_jsonc
from tools.verify.runner import CheckResult
from tools.verify.templates import ParsedPipeline, check_template_images

_V1_FLAT_TOP_KEYS: frozenset[str] = frozenset(
    {
        "roi",
        "roi_offset",
        "expected",
        "template",
        "threshold",
        "method",
        "green_mask",
        "target",
        "target_offset",
        "begin",
        "end",
        "duration",
        "key",
        "input_text",
        "custom_recognition",
        "custom_recognition_param",
        "custom_action",
        "custom_action_param",
        "order_by",
        "index",
        "all_of",
        "any_of",
        "sub_name",
        "box_index",
        "lower",
        "upper",
        "count",
        "connected",
        "only_rec",
        "model",
    }
)


def _strip_route_prefixes(name: str) -> str:
    clean = name
    while clean.startswith(("[JumpBack]", "[Anchor]")):
        if clean.startswith("[JumpBack]"):
            clean = clean[len("[JumpBack]") :]
        elif clean.startswith("[Anchor]"):
            clean = clean[len("[Anchor]") :]
    return clean


def _read_production_go_blob(root: Path) -> str:
    """聚合 cmd/ 与 internal/ 生产源码（含嵌入式 JSON，排除 *_test.go）。"""
    chunks: list[str] = []
    for src_dir in (root / "cmd", root / "internal"):
        if not src_dir.is_dir():
            continue
        for path in sorted(src_dir.rglob("*")):
            if not path.is_file() or path.name.endswith("_test.go"):
                continue
            if path.suffix in {".go", ".json"}:
                chunks.append(path.read_text(encoding="utf-8", errors="ignore"))
    return "\n".join(chunks)


def _collect_entry_roots(root: Path, all_nodes: set[str], go_blob: str) -> set[str]:
    """收集 interface.json、assets/tasks/** 与生产 Go 代码引用的全部入口节点。"""
    roots: set[str] = set()

    def _walk(val: object) -> None:
        if isinstance(val, str):
            clean = _strip_route_prefixes(val)
            if clean in all_nodes:
                roots.add(clean)
        elif isinstance(val, list):
            for item in val:
                _walk(item)
        elif isinstance(val, dict):
            for k, v in val.items():
                if isinstance(k, str) and k in all_nodes:
                    roots.add(k)
                _walk(v)

    iface_file = root / "assets" / "interface.json"
    if iface_file.is_file():
        _walk(load_jsonc(iface_file))
    tasks_dir = root / "assets" / "tasks"
    if tasks_dir.is_dir():
        for tf in sorted(tasks_dir.rglob("*.json")):
            _walk(load_jsonc(tf))
    for node in all_nodes:
        if node in go_blob:
            roots.add(node)
    return roots


def _load_pipelines(
    root: Path,
) -> tuple[list[ParsedPipeline], set[str], dict[str, str], list[str], int]:
    """加载 base 与 overlay 管线文件，校验覆盖层节点必须在 base 中存在。"""
    asset_res = root / "assets" / "resource"
    asset_adb = root / "assets" / "resource_adb"
    base_pipes = (
        sorted((asset_res / "base" / "pipeline").rglob("*.json"))
        if (asset_res / "base" / "pipeline").is_dir()
        else []
    )
    overlay_pipes = [
        *(
            sorted((asset_res / "en_us" / "pipeline").rglob("*.json"))
            if (asset_res / "en_us" / "pipeline").is_dir()
            else []
        ),
        *(sorted((asset_adb / "pipeline").rglob("*.json")) if (asset_adb / "pipeline").is_dir() else []),
    ]
    all_nodes: set[str] = set()
    node_file: dict[str, str] = {}
    parsed: list[ParsedPipeline] = []
    errors: list[str] = []

    for pf in base_pipes:
        try:
            doc = load_jsonc(pf)
        except (OSError, ValueError, json.JSONDecodeError) as exc:
            errors.append(f"{pf.relative_to(root).as_posix()}: {exc}")
            continue
        if isinstance(doc, dict):
            rel = pf.relative_to(root).as_posix()
            parsed.append((pf, cast("dict[str, object]", doc), False))
            for k in doc:
                if not k.startswith("$"):
                    all_nodes.add(k)
                    node_file[k] = rel

    for pf in overlay_pipes:
        try:
            doc = load_jsonc(pf)
        except (OSError, ValueError, json.JSONDecodeError) as exc:
            errors.append(f"{pf.relative_to(root).as_posix()}: {exc}")
            continue
        if isinstance(doc, dict):
            parsed.append((pf, cast("dict[str, object]", doc), True))
            for k in doc:
                if not k.startswith("$") and k not in all_nodes:
                    errors.append(
                        f"{pf.relative_to(root).as_posix()}: overlay node '{k}' missing in assets/resource"
                    )

    return parsed, all_nodes, node_file, errors, len(base_pipes) + len(overlay_pipes)


def check_pipelines(root: Path) -> list[CheckResult]:
    """执行 Pipeline 全量 DAG/可达性/规范检查与模板图片闭环门禁。"""
    started = perf_counter()
    parsed, all_nodes, node_file, errors, file_count = _load_pipelines(root)
    adj: dict[str, set[str]] = {n: set() for n in all_nodes}

    for pf, doc, is_overlay in parsed:
        rel = pf.relative_to(root).as_posix()
        for nname, ndata in doc.items():
            if nname.startswith("$") or not isinstance(ndata, dict):
                continue
            bad_v1 = sorted(_V1_FLAT_TOP_KEYS.intersection(ndata.keys()))
            if bad_v1:
                errors.append(f"{rel}:{nname} uses forbidden Pipeline v1 flat field(s): {bad_v1}")
            if "doc" in ndata:
                errors.append(f"{rel}:{nname} uses forbidden 'doc' field (use 'desc' or JSONC // comments)")
            post_delay = ndata.get("post_delay")
            if isinstance(post_delay, (int, float)) and post_delay >= 1500:
                errors.append(
                    f"{rel}:{nname} has blind post_delay={post_delay} (>= 1500ms; use post_wait_freezes instead)"
                )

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
                            f"{rel}:{nname}.{field} -> duplicate route '{clean_target}' "
                            f"(already in {seen_routes[clean_target]})"
                        )
                    else:
                        seen_routes[clean_target] = field
                    if clean_target.startswith("[Anchor]"):
                        continue
                    if clean_target not in all_nodes:
                        errors.append(f"{rel}:{nname}.{field} -> missing node '{clean_target}'")
                    elif not is_overlay:
                        adj[nname].add(clean_target)
            if not is_overlay:
                raw_text = json.dumps(ndata, ensure_ascii=False)
                for cand in all_nodes:
                    if cand != nname and (f'"{cand}"' in raw_text or f']{cand}"' in raw_text):
                        adj[nname].add(cand)

    go_blob = _read_production_go_blob(root)
    entry_roots = _collect_entry_roots(root, all_nodes, go_blob)
    reachable = set(entry_roots)
    queue = list(entry_roots)
    while queue:
        cur = queue.pop()
        for nxt in adj.get(cur, ()):
            if nxt not in reachable:
                reachable.add(nxt)
                queue.append(nxt)
    for dead in sorted(all_nodes - reachable):
        errors.append(
            f"{node_file.get(dead, 'assets/resource/base/pipeline')}:{dead} is unreachable "
            "(0-ref dead node from interface/tasks/Go runtime)"
        )

    dag_summary = (
        "\n".join(errors)
        if errors
        else f"{file_count} pipeline files, {len(all_nodes)} nodes (100% reachable), 0 dangling."
    )
    dag_res = CheckResult("pipelines/dag", 1 if errors else 0, perf_counter() - started, dag_summary)
    return [dag_res, check_template_images(root, parsed, go_blob)]
