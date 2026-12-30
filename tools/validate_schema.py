#!/usr/bin/env python3
"""Official MaaEnd-aligned JSONC Schema & ProjectInterface V2 integrity validator for MaaSilverPalace."""

from __future__ import annotations

import argparse
import json
import re
import sys
from copy import deepcopy
from pathlib import Path
from typing import Any

from jsonschema import Draft7Validator, Draft202012Validator
from referencing import Registry, Resource
from referencing.jsonschema import DRAFT7, DRAFT202012

ROOT = Path(__file__).resolve().parents[1]
THREE_D_TASKS = frozenset(
    {
        "CombatStamina",
        "RunBounties",
        "RunHilbert",
        "PrologueAssist",
        "Coffeehouse",
        "ScarletGambit",
    }
)
FORBIDDEN_BG_CONTROLLERS = frozenset({"Win32-Background", "MacOS-Background"})
STRIP_PREFIXES = ("[JumpBack]", "[Anchor]")


def strip_jsonc(text: str) -> str:
    """Strip // and /* */ comments and trailing commas outside JSON string literals."""
    no_comments: list[str] = []
    state = 0  # 0=normal, 1=in_string, 2=escaped
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        if state == 0:
            if ch == '"':
                no_comments.append(ch)
                state = 1
                i += 1
            elif i + 1 < n and text[i : i + 2] == "//":
                while i < n and text[i] != "\n":
                    i += 1
                if i < n:
                    no_comments.append("\n")
                    i += 1
            elif i + 1 < n and text[i : i + 2] == "/*":
                i += 2
                while i + 1 < n and text[i : i + 2] != "*/":
                    if text[i] == "\n":
                        no_comments.append("\n")
                    i += 1
                i += 2
            else:
                no_comments.append(ch)
                i += 1
        elif state == 1:
            no_comments.append(ch)
            if ch == "\\":
                state = 2
            elif ch == '"':
                state = 0
            i += 1
        else:
            no_comments.append(ch)
            state = 1
            i += 1

    cleaned = "".join(no_comments)
    out: list[str] = []
    state = 0
    m = len(cleaned)
    i = 0
    while i < m:
        ch = cleaned[i]
        if state == 0:
            if ch == '"':
                out.append(ch)
                state = 1
            elif ch == ",":
                j = i + 1
                while j < m and cleaned[j] in (" ", "\t", "\r", "\n"):
                    j += 1
                if j < m and cleaned[j] in ("}", "]"):
                    i += 1
                    continue
                out.append(ch)
            else:
                out.append(ch)
        elif state == 1:
            out.append(ch)
            if ch == "\\":
                state = 2
            elif ch == '"':
                state = 0
        else:
            out.append(ch)
            state = 1
        i += 1
    return "".join(out)


def load_jsonc(file_path: Path) -> Any:
    return json.loads(strip_jsonc(file_path.read_text(encoding="utf-8")))


def _get_validator_class(schema: dict[str, Any]) -> type[Draft7Validator] | type[Draft202012Validator]:
    schema_uri = str(schema.get("$schema", ""))
    if "draft-07" in schema_uri or "draft/07" in schema_uri:
        return Draft7Validator
    return Draft202012Validator


def _create_validator(
    schema: dict[str, Any], schema_store: dict[str, dict[str, Any]]
) -> Draft7Validator | Draft202012Validator:
    validator_cls = _get_validator_class(schema)
    spec = DRAFT202012 if validator_cls is Draft202012Validator else DRAFT7
    registry: Registry[Any] = Registry()
    for uri, content in schema_store.items():
        resource = Resource.from_contents(content, default_specification=spec)
        registry = registry.with_resource(uri, resource)
    return validator_cls(schema, registry=registry)


def _create_overlay_schema(pipeline_schema: dict[str, Any]) -> dict[str, Any]:
    schema = deepcopy(pipeline_schema)
    for name, definition in schema["$defs"].items():
        if name in ("And", "Or", "Shell"):
            definition.pop("required", None)
        if name in ("CustomAction", "CustomRecognition"):
            continue
        alternatives = definition.get("anyOf")
        if alternatives and all(set(option) == {"required"} for option in alternatives):
            definition.pop("anyOf")
    return schema


def _collect_dollar_keys(obj: Any, out: set[str]) -> None:
    if isinstance(obj, str) and obj.startswith("$") and len(obj) > 1:
        out.add(obj[1:])
    elif isinstance(obj, dict):
        for k, v in obj.items():
            if k != "$schema":
                _collect_dollar_keys(v, out)
    elif isinstance(obj, list):
        for item in obj:
            _collect_dollar_keys(item, out)


def _strip_route_prefix(ref: str) -> str:
    cur = ref
    changed = True
    while changed:
        changed = False
        for pre in STRIP_PREFIXES:
            if cur.startswith(pre):
                cur = cur[len(pre) :]
                changed = True
    return cur


def _resolve_asset_rel_dir(assets_dir: Path, raw_rel: str) -> Path:
    cleaned = raw_rel.replace("{PROJECT_DIR}/", "").replace("{PROJECT_DIR}", "").lstrip("./")
    return assets_dir / cleaned


def _validate_file(
    file_path: Path,
    validator: Draft7Validator | Draft202012Validator,
    errors_out: list[str],
    *,
    quiet: bool,
) -> None:
    try:
        data = load_jsonc(file_path)
        errs = list(validator.iter_errors(data))
        if errs:
            for err in errs[:10]:
                path_str = "/" + "/".join(str(p) for p in err.path) if err.path else "/"
                errors_out.append(f"{file_path}: {path_str}: {err.message}")
        elif not quiet:
            print(f"OK {file_path}")
    except Exception as exc:
        errors_out.append(f"{file_path}: {exc}")


def run_validation(
    root: Path = ROOT,
    *,
    quiet: bool = False,
) -> tuple[bool, str]:
    errors: list[str] = []
    schema_dir = (root / "tools" / "schema").resolve()
    assets_dir = root / "assets"
    tasks_dir = assets_dir / "tasks"
    base_res_dir = assets_dir / "resource" / "base"
    overlay_res_dirs = [
        p for p in sorted((assets_dir / "resource").iterdir()) if p.is_dir() and p.name != "base"
    ]
    adb_res_dir = assets_dir / "resource_adb"
    if adb_res_dir.is_dir():
        overlay_res_dirs.append(adb_res_dir)

    # 1. Load official MaaEnd/MaaFramework JSON schemas
    schema_store: dict[str, dict[str, Any]] = {}
    for sf in sorted(schema_dir.rglob("*.json")):
        schema_obj = load_jsonc(sf)
        rel = sf.relative_to(schema_dir).as_posix()
        for key in (sf.as_uri(), f"./{rel}", rel, f"/{rel}"):
            schema_store[key] = schema_obj

    pipeline_schema_path = schema_dir / "pipeline.schema.json"
    pipeline_schema = load_jsonc(pipeline_schema_path)
    for kind, custom_field in (("Action", "custom_action"), ("Recognition", "custom_recognition")):
        cond = {
            "if": {"required": [custom_field]},
            "then": {"$ref": f"#/$defs/Custom{kind}Schema"},
        }
        pipeline_schema["$defs"][f"{kind}PropertyFieldsV1"]["allOf"].append(cond)
        pipeline_schema["$defs"][f"{kind}PropertyFieldsV2"]["properties"]["param"]["allOf"].append(cond)
    p_uri = pipeline_schema_path.as_uri()
    pipeline_schema.setdefault("$id", p_uri)
    schema_store[p_uri] = pipeline_schema

    base_pipe_val = _create_validator(pipeline_schema, schema_store)
    overlay_schema = _create_overlay_schema(pipeline_schema)
    overlay_pipe_val = _create_validator(overlay_schema, {**schema_store, p_uri: overlay_schema})

    iface_schema_path = schema_dir / "interface.schema.json"
    iface_schema = load_jsonc(iface_schema_path)
    schema_store[iface_schema_path.as_uri()] = iface_schema
    iface_val = _create_validator(iface_schema, schema_store)

    import_schema_path = schema_dir / "interface_import.schema.json"
    import_schema = load_jsonc(import_schema_path)
    schema_store[import_schema_path.as_uri()] = import_schema
    import_val = _create_validator(import_schema, schema_store)

    # 2. Validate pipeline JSON/JSONC files against official pipeline.schema.json
    pipe_files_checked = 0
    for pf in sorted((base_res_dir / "pipeline").rglob("*.json")):
        _validate_file(pf, base_pipe_val, errors, quiet=quiet)
        pipe_files_checked += 1
    for ov_dir in overlay_res_dirs:
        ov_pipe = ov_dir / "pipeline"
        if ov_pipe.is_dir():
            for pf in sorted(ov_pipe.rglob("*.json")):
                _validate_file(pf, overlay_pipe_val, errors, quiet=quiet)
                pipe_files_checked += 1

    # 3. Validate interface.json and all imported task files against official PIv2 schemas
    iface_path = assets_dir / "interface.json"
    _validate_file(iface_path, iface_val, errors, quiet=quiet)

    non_ascii = [
        p.relative_to(root).as_posix()
        for p in sorted(tasks_dir.rglob("*"))
        if p.is_file() and not all(ord(c) < 128 for c in p.name)
    ]
    if non_ascii:
        errors.append(f"Non-ASCII filenames under assets/tasks/: {non_ascii}")

    task_files = sorted(tasks_dir.rglob("*.json"))
    for tf in task_files:
        _validate_file(tf, import_val, errors, quiet=quiet)

    # 4. Cross-file integrity: imports, resource bundles, i18n parity, controller honesty, DAG, hotkeys
    iface_doc = load_jsonc(iface_path)
    for imp in iface_doc.get("import", []):
        if not (assets_dir / imp).is_file():
            errors.append(f"Missing imported task file: assets/{imp}")

    for res_entry in iface_doc.get("resource", []):
        raw_paths = res_entry.get("path", [])
        if isinstance(raw_paths, str):
            raw_paths = [raw_paths]
        for rp in raw_paths:
            if not _resolve_asset_rel_dir(assets_dir, rp).is_dir():
                errors.append(f"Missing resource bundle directory '{rp}' declared in resource '{res_entry.get('name')}'")

    for ctrl_entry in iface_doc.get("controller", []):
        attach_paths = ctrl_entry.get("attach_resource_path", [])
        if isinstance(attach_paths, str):
            attach_paths = [attach_paths]
        for ap in attach_paths:
            if not _resolve_asset_rel_dir(assets_dir, ap).is_dir():
                errors.append(
                    f"Missing attach_resource_path directory '{ap}' declared on controller '{ctrl_entry.get('name')}'"
                )

    dollar_keys: set[str] = set()
    _collect_dollar_keys(iface_doc, dollar_keys)

    all_options: dict[str, dict[str, Any]] = {}
    all_tasks: list[dict[str, Any]] = []
    for tf in task_files:
        tdoc = load_jsonc(tf)
        _collect_dollar_keys(tdoc, dollar_keys)
        for opt_k, opt_v in tdoc.get("option", {}).items():
            if opt_k in all_options:
                errors.append(f"Duplicate option '{opt_k}' in {tf.relative_to(root).as_posix()}")
            all_options[opt_k] = opt_v
        raw_tasks = tdoc.get("task", [])
        if isinstance(raw_tasks, dict):
            all_tasks.append(raw_tasks)
        elif isinstance(raw_tasks, list):
            all_tasks.extend(raw_tasks)

    if "StartGame_MonthlyCard" in all_options:
        errors.append(
            "StartGame_MonthlyCard option must remain removed (handled automatically in SceneAnyEnterWorld)"
        )

    for tk in all_tasks:
        tname = str(tk.get("name", ""))
        if tname in THREE_D_TASKS:
            bad_ctrls = FORBIDDEN_BG_CONTROLLERS.intersection(tk.get("controller", []))
            if bad_ctrls:
                errors.append(
                    f"3D task '{tname}' lists forbidden background controllers: {sorted(bad_ctrls)}"
                )

    for loc_name in ("zh_cn.json", "en_us.json"):
        loc_doc = load_jsonc(assets_dir / "locales" / "interface" / loc_name)
        missing_keys = sorted(k for k in dollar_keys if k not in loc_doc)
        if missing_keys:
            errors.append(f"Locale {loc_name} missing {len(missing_keys)} key(s): {missing_keys[:10]}")

    base_nodes: dict[str, dict[str, Any]] = {}
    for pf in sorted((base_res_dir / "pipeline").rglob("*.json")):
        pdoc = load_jsonc(pf)
        for nname, nbody in pdoc.items():
            if nname.startswith("$"):
                continue
            if nname in base_nodes:
                errors.append(f"Duplicate base pipeline node '{nname}' in {pf.relative_to(root).as_posix()}")
            if isinstance(nbody, dict):
                base_nodes[nname] = nbody

    for nname, nbody in base_nodes.items():
        for field in ("next", "on_error"):
            refs = nbody.get(field, [])
            if isinstance(refs, str):
                refs = [refs]
            for ref in refs or []:
                target = ref if isinstance(ref, str) else (ref.get("name") if isinstance(ref, dict) else None)
                if isinstance(target, str):
                    if "[Anchor]" in target:
                        continue
                    clean = _strip_route_prefix(target)
                    if clean not in base_nodes:
                        errors.append(f"Dangling pipeline reference {nname}.{field} -> '{target}'")

    hotkey_targets = 0
    for opt_name, opt_body in all_options.items():
        if opt_body.get("type") == "hotkey":
            for target_node, patch in opt_body.get("pipeline_override", {}).items():
                hotkey_targets += 1
                if target_node not in base_nodes:
                    errors.append(f"Hotkey '{opt_name}' overrides missing pipeline node '{target_node}'")
                key_expr = str(patch.get("key", ""))
                if not re.match(r"^\{Keymap\w+\.primary\}$", key_expr):
                    errors.append(
                        f"Hotkey '{opt_name}' target '{target_node}' has invalid key placeholder '{key_expr}'"
                    )

    summary = (
        f"{len(task_files)} task files, {pipe_files_checked} pipeline files ({len(base_nodes)} base nodes), "
        f"{len(dollar_keys)} i18n keys, {hotkey_targets} hotkey targets: 0 errors."
    )
    if errors:
        return False, "\n".join(errors)
    return True, summary


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Validate MaaSilverPalace PIv2 & Pipeline JSON/JSONC files.")
    parser.add_argument("--root", type=Path, default=ROOT, help="Repository root directory")
    parser.add_argument("--quiet", action="store_true", help="Suppress per-file OK lines")
    args = parser.parse_args(argv)

    ok, summary = run_validation(args.root.resolve(), quiet=bool(args.quiet))
    print(summary)
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
