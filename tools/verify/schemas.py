"""业务数据目录 data/ 与 tools/schema/ 的 JSON Schema 校验。"""

from __future__ import annotations

import json
from pathlib import Path
from time import perf_counter
from typing import Protocol, cast

from jsonschema import SchemaError, ValidationError, validators

from tools.verify.runner import CheckResult

_DIRECT_DATASETS: tuple[tuple[str, str], ...] = (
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
)


class _SchemaValidator(Protocol):
    def validate(self, instance: object) -> None: ...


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
    """将 data/combat/ 分片重组为完整关卡校验文档。"""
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
    """将红藤秘弈知情者分层分片合并为单一数组供 Schema 校验。"""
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


def _validate_tool_schemas(root: Path, errors: list[str]) -> int:
    """校验 tools/schema/*.schema.json 自身的合法性。"""
    tool_schema_dir = root / "tools" / "schema"
    count = 0
    if not tool_schema_dir.is_dir():
        return 0
    for sp in sorted(tool_schema_dir.glob("*.schema.json")):
        try:
            _compile_validator(_load_schema(sp))
            count += 1
        except (OSError, json.JSONDecodeError, SchemaError) as exc:
            errors.append(f"{sp.relative_to(root).as_posix()}: {exc}")
    return count


def check_schemas(root: Path) -> CheckResult:
    """校验 schemas/、tools/schema/ 与 data/ 全量静态数据集。"""
    started = perf_counter()
    errors: list[str] = []
    compiled: dict[str, _SchemaValidator] = {}

    schema_dir = root / "schemas"
    if schema_dir.is_dir():
        for sp in sorted(schema_dir.glob("*.schema.json")):
            try:
                compiled[sp.name] = _compile_validator(_load_schema(sp))
            except (OSError, json.JSONDecodeError, SchemaError) as exc:
                errors.append(f"{sp.relative_to(root).as_posix()}: {exc}")

    tool_schema_count = _validate_tool_schemas(root, errors)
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

        for rel_file, schema_name in _DIRECT_DATASETS:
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
        "\n".join(errors)
        if errors
        else f"{len(compiled)} data schemas + {tool_schema_count} tool schemas loaded, {checked} dataset checks."
    )
    return CheckResult("schemas/validate", 1 if errors else 0, perf_counter() - started, summary)
