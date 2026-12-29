"""MaaSilverPalace 仓库分层校验子包。"""

from __future__ import annotations

from tools.verify.build_test import run_build, run_tests
from tools.verify.contracts import run_contracts
from tools.verify.lint import run_lint
from tools.verify.pipelines import check_pipelines
from tools.verify.runner import (
    DEV_SCOPES,
    FAST_SCOPES,
    FINAL_SCOPES,
    ROOT,
    SCOPES,
    TIER_ALIASES,
    CheckResult,
    Scope,
    expand_scopes,
    run_cmd,
)
from tools.verify.schemas import check_schemas

__all__ = [
    "DEV_SCOPES",
    "FAST_SCOPES",
    "FINAL_SCOPES",
    "ROOT",
    "SCOPES",
    "TIER_ALIASES",
    "CheckResult",
    "Scope",
    "expand_scopes",
    "run_scope",
]


def run_scope(scope: Scope, *, root=ROOT) -> list[CheckResult]:
    """按 scope 分发至对应校验模块。"""
    if scope == "contracts":
        return run_contracts(root)
    if scope == "archgate":
        return [run_cmd("archgate/ag", ["go", "run", "./tools/archgate"], cwd=root)]
    if scope == "schemas":
        return [check_schemas(root)]
    if scope == "pipelines":
        return check_pipelines(root)
    if scope == "lint":
        return run_lint(root)
    if scope == "build":
        return run_build(root)
    if scope == "tests-fast":
        return run_tests(root, fast=True)
    if scope == "tests":
        return run_tests(root, fast=False)
    return []
