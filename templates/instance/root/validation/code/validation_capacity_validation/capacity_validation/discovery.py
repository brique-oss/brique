"""Static test discovery: safe enough to inspect coverage before executing test code."""
from __future__ import annotations

import ast
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .coverage import Association, Waiver


@dataclass
class Discovery:
    roots: list[Path]
    associations: list[Association] = field(default_factory=list)
    waivers: list[Waiver] = field(default_factory=list)
    errors: list[dict[str, Any]] = field(default_factory=list)
    limitations: list[dict[str, Any]] = field(default_factory=list)


def test_roots(context_dir: Path) -> tuple[list[Path], list[dict[str, Any]]]:
    """Return contractual suites owned by the Context that declares the Capacity."""
    roots: list[Path] = []
    limitations: list[dict[str, Any]] = []
    conventional = context_dir / "test"
    # A directory that is itself a child Context is not the owner's test suite.
    if conventional.is_dir() and not (conventional / "context.json").is_file() and any(conventional.rglob("*.py")):
        roots.append(conventional)
    # Older instances may still have the former plural layout. The template's
    # contractual suites live in test/; wrapper-internal tests are excluded.
    alternate = context_dir / "tests" / "contract"
    if alternate.is_dir() and any(alternate.rglob("*.py")):
        roots.append(alternate)
    return roots, limitations


def default_test_pattern(roots: list[Path], capacity_ref: str) -> str:
    """Use the Capacity's own file when present. Retain legacy suite discovery."""
    name = capacity_ref.rsplit("/", 1)[-1].replace(".", "_")
    filename = f"test_{name}_contract.py"
    return filename if any((root / filename).is_file() for root in roots) else "test*.py"


def discover(context_dir: Path, capacity_ref: str) -> Discovery:
    roots, limitations = test_roots(context_dir)
    found = Discovery(roots=roots, limitations=limitations)
    if not roots:
        found.errors.append({"kind": "test_discovery", "message": "no contractual test directory found"})
        return found
    for root in roots:
        for path in sorted(root.rglob("*.py")):
            _inspect_file(found, root, path, capacity_ref)
    return found


def _literal_string(node: ast.AST | None, constants: dict[str, str] | None = None) -> str:
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value
    if isinstance(node, ast.Name) and constants is not None:
        return constants.get(node.id, "")
    return ""


def _literal_reference(node: ast.AST) -> Any:
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value
    try:
        value = ast.literal_eval(node)
    except (ValueError, TypeError):
        return None
    if isinstance(value, dict) and isinstance(value.get("id"), str) and isinstance(value.get("description"), str):
        return {"id": value["id"], "description": value["description"]}
    return None


def _capacity_matches(declared: str, target: str) -> bool:
    if not declared:
        return False
    return declared == target or declared == target.rsplit("/", 1)[-1]


def _decorator(call: ast.AST, name: str) -> ast.Call | None:
    if not isinstance(call, ast.Call):
        return None
    function = call.func
    actual = function.id if isinstance(function, ast.Name) else function.attr if isinstance(function, ast.Attribute) else ""
    return call if actual == name else None


def _class_capacity(node: ast.ClassDef, constants: dict[str, str]) -> str:
    for statement in node.body:
        if isinstance(statement, (ast.Assign, ast.AnnAssign)):
            targets = statement.targets if isinstance(statement, ast.Assign) else [statement.target]
            if any(isinstance(target, ast.Name) and target.id in {"CAP", "CAPACITY_REF"} for target in targets):
                return _literal_string(statement.value, constants)
    return ""


def _module_constants(tree: ast.Module) -> dict[str, str]:
    constants: dict[str, str] = {}
    for statement in tree.body:
        if not isinstance(statement, (ast.Assign, ast.AnnAssign)):
            continue
        targets = statement.targets if isinstance(statement, ast.Assign) else [statement.target]
        value = _literal_string(statement.value, constants)
        if value:
            for target in targets:
                if isinstance(target, ast.Name):
                    constants[target.id] = value
    return constants


def _inspect_file(found: Discovery, root: Path, path: Path, capacity_ref: str) -> None:
    try:
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
    except (OSError, SyntaxError, UnicodeError) as exc:
        found.errors.append({"kind": "test_parse", "path": str(path), "message": str(exc)})
        return
    module = ".".join(path.relative_to(root).with_suffix("").parts)
    constants = _module_constants(tree)
    for node in tree.body:
        if not isinstance(node, ast.ClassDef):
            continue
        class_capacity = _class_capacity(node, constants)
        for member in node.body:
            if not isinstance(member, (ast.FunctionDef, ast.AsyncFunctionDef)) or not member.name.startswith("test"):
                continue
            test_id = f"{module}.{node.name}.{member.name}"
            for raw in member.decorator_list:
                call = _decorator(raw, "covers")
                if call is not None:
                    declared = next((_literal_string(item.value, constants) for item in call.keywords if item.arg == "capacity"), "") or class_capacity
                    refs = tuple(value for value in (_literal_reference(arg) for arg in call.args) if value is not None)
                    if _capacity_matches(declared, capacity_ref):
                        found.associations.append(Association(test_id, capacity_ref, refs, str(path), member.lineno))
                waiver = _decorator(raw, "waive")
                if waiver is not None:
                    declared = next((_literal_string(item.value, constants) for item in waiver.keywords if item.arg == "capacity"), "") or class_capacity
                    reason = next((_literal_string(item.value) for item in waiver.keywords if item.arg == "reason"), "")
                    reference = _literal_string(waiver.args[0]) if waiver.args else ""
                    if _capacity_matches(declared, capacity_ref):
                        found.waivers.append(Waiver(capacity_ref, reference, reason, str(path), member.lineno))
