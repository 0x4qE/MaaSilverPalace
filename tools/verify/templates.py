"""Pipeline TemplateMatch 与 base/image 模板图片闭环门禁。"""

from __future__ import annotations

from pathlib import Path
from time import perf_counter

from tools.verify.runner import CheckResult

ParsedPipeline = tuple[Path, dict[str, object], bool]


def _extract_template_refs(rec: object, out: list[str]) -> None:
    """递归提取 TemplateMatch（含 And/Or 子识别）中的 template 相对路径。"""
    if not isinstance(rec, dict):
        return
    rec_type = rec.get("type")
    param = rec.get("param")
    if not isinstance(param, dict):
        return
    if rec_type == "TemplateMatch":
        tpl = param.get("template")
        if isinstance(tpl, str):
            out.append(tpl)
        elif isinstance(tpl, list):
            out.extend(item for item in tpl if isinstance(item, str))
    for group_key in ("all_of", "any_of"):
        sub_list = param.get(group_key)
        if isinstance(sub_list, list):
            for sub in sub_list:
                if isinstance(sub, dict):
                    _extract_template_refs(sub.get("recognition"), out)


def check_template_images(
    root: Path,
    parsed: list[ParsedPipeline],
    go_blob: str,
) -> CheckResult:
    """校验 TemplateMatch 引用存在性，并拦截 base/image 下的 0 引用孤儿图。"""
    started = perf_counter()
    base_img_dir = root / "assets" / "resource" / "base" / "image"
    errors: list[str] = []
    pipeline_refs: set[str] = set()

    for pf, doc, _is_overlay in parsed:
        rel_pf = pf.relative_to(root).as_posix()
        bundle_img_dir = pf.parents[1] / "image" if "pipeline" in pf.parts else base_img_dir
        for nname, ndata in doc.items():
            if nname.startswith("$") or not isinstance(ndata, dict):
                continue
            refs: list[str] = []
            _extract_template_refs(ndata.get("recognition"), refs)
            for ref in refs:
                norm = ref.replace("\\", "/").lstrip("/")
                pipeline_refs.add(norm)
                if not (base_img_dir / norm).is_file() and not (bundle_img_dir / norm).is_file():
                    errors.append(f"{rel_pf}:{nname} TemplateMatch missing image '{norm}'")

    data_chunks = [
        jf.read_text(encoding="utf-8", errors="ignore")
        for jf in sorted((root / "data").rglob("*.json"))
        if jf.is_file()
    ]
    data_blob = "\n".join(data_chunks)
    matcher_go = root / "internal" / "domain" / "prologue" / "matcher.go"
    prologue_blob = matcher_go.read_text(encoding="utf-8", errors="ignore") if matcher_go.is_file() else ""
    uses_avatar_dir = "LoadAvatarMatcher" in go_blob

    all_images = sorted(base_img_dir.rglob("*.png")) if base_img_dir.is_dir() else []
    for img_path in all_images:
        rel = img_path.relative_to(base_img_dir).as_posix()
        if rel in pipeline_refs or rel in go_blob or rel in data_blob:
            continue
        if rel.startswith("avatars/") and uses_avatar_dir:
            continue
        if rel.startswith("prologue/") and f'"{img_path.stem}"' in prologue_blob:
            continue
        errors.append(
            f"assets/resource/base/image/{rel} is a 0-ref orphan image "
            "(not referenced by pipelines, data/, or production Go)"
        )

    summary = (
        "\n".join(errors)
        if errors
        else f"{len(all_images)} base template images verified, "
        f"{len(pipeline_refs)} pipeline TemplateMatch refs, 0 orphans."
    )
    return CheckResult("pipelines/templates", 1 if errors else 0, perf_counter() - started, summary)
