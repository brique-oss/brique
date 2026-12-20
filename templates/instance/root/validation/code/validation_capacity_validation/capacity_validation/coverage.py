"""Declarations and deterministic matching of tests to contract guarantees."""
from __future__ import annotations

import hashlib
from dataclasses import dataclass, field
from typing import Any, Callable, Iterable, Mapping


@dataclass(frozen=True)
class Guarantee:
    id: str
    section: str
    index: int
    text: str

    def as_dict(self) -> dict[str, Any]:
        return {"id": self.id, "description": self.text, "section": self.section, "index": self.index}


@dataclass(frozen=True)
class Association:
    test_id: str
    capacity_ref: str
    references: tuple[Any, ...]
    source: str = ""
    line: int = 0


@dataclass(frozen=True)
class Waiver:
    capacity_ref: str
    reference: str
    reason: str
    source: str = ""
    line: int = 0


@dataclass
class CoverageReport:
    guarantees: list[Guarantee]
    associations: list[Association]
    matched: dict[str, list[str]] = field(default_factory=dict)
    uncovered: list[dict[str, Any]] = field(default_factory=list)
    stale: list[dict[str, Any]] = field(default_factory=list)
    ambiguous: list[dict[str, Any]] = field(default_factory=list)


def _reference(reference: Any) -> tuple[str, str, Any]:
    if isinstance(reference, str) and reference.strip():
        description = reference.strip()
        return "", description, description
    if isinstance(reference, Mapping):
        identifier = reference.get("id")
        description = reference.get("description")
        if isinstance(identifier, str) and identifier.strip() and isinstance(description, str) and description.strip():
            normalized = {"id": identifier.strip(), "description": description.strip()}
            return normalized["id"], normalized["description"], normalized
    raise ValueError("a coverage reference must be non-empty text or {'id': ..., 'description': ...}")


def covers(*references: Any, capacity: str = "") -> Callable[[Callable[..., Any]], Callable[..., Any]]:
    """Associate a test with explicit guarantee id/description pairs.

    ``capacity`` is optional when the surrounding class declares ``CAPACITY_REF``
    or ``CAP``. Leading-text strings remain accepted for the existing Agentic
    suite, but new tests should carry both fields returned by the validator.
    """
    if not references:
        raise ValueError("@covers requires one or more guarantee references")
    normalized = tuple(_reference(item)[2] for item in references)

    def decorate(test: Callable[..., Any]) -> Callable[..., Any]:
        setattr(test, "_brique_covers", {"capacity": capacity, "references": normalized})
        # Compatibility with the original agentic coverage collector.
        setattr(test, "_covers", tuple(_reference(item)[1] for item in references))
        return test

    return decorate


def waive(reference: str, reason: str, *, capacity: str = "") -> Callable[[Any], Any]:
    """Declare an explicit, reasoned inability/dispensation; never counts as coverage."""
    if not reference.strip() or not reason.strip():
        raise ValueError("@waive requires a guarantee reference and a reason")

    def decorate(target: Any) -> Any:
        current = list(getattr(target, "_brique_waivers", ()))
        current.append({"capacity": capacity, "reference": reference, "reason": reason})
        setattr(target, "_brique_waivers", tuple(current))
        return target

    return decorate


def contract_guarantees(contract: dict[str, Any]) -> list[Guarantee]:
    """Return every normative root clause with a deterministic derived identifier."""
    result: list[Guarantee] = []
    occurrences: dict[str, int] = {}
    for section in ("morphing", "invariants", "success", "failure"):
        value = contract.get(section)
        clauses: Iterable[Any] = [value] if isinstance(value, str) else value if isinstance(value, list) else []
        for index, clause in enumerate(clauses):
            if isinstance(clause, str) and clause.strip():
                description = clause.strip()
                digest = hashlib.sha256(f"{section}\0{description}".encode("utf-8")).hexdigest()[:12]
                base_id = f"{section}:{digest}"
                occurrences[base_id] = occurrences.get(base_id, 0) + 1
                identifier = base_id if occurrences[base_id] == 1 else f"{base_id}:{occurrences[base_id]}"
                result.append(Guarantee(identifier, section, index, description))
    return result


def calculate_coverage(guarantees: list[Guarantee], associations: list[Association]) -> CoverageReport:
    report = CoverageReport(guarantees, associations)
    report.matched = {item.id: [] for item in guarantees}
    for association in associations:
        for reference in association.references:
            reference_id, description, normalized = _reference(reference)
            exact = [item for item in guarantees if item.id == reference_id] if reference_id else []
            matches = exact if reference_id else [item for item in guarantees if item.text.startswith(description)]
            record = {
                "test_id": association.test_id,
                "reference": normalized,
                "source": association.source,
                "line": association.line,
            }
            if not matches:
                report.stale.append({**record, "reason": "unknown_id" if reference_id else "unknown_description"})
            elif reference_id and matches[0].text != description:
                report.stale.append({
                    **record,
                    "reason": "description_mismatch",
                    "current": matches[0].as_dict(),
                })
            elif len(matches) > 1:
                report.ambiguous.append({**record, "matches": [item.as_dict() for item in matches]})
            else:
                report.matched[matches[0].id].append(association.test_id)
    report.uncovered = [item.as_dict() for item in guarantees if not report.matched[item.id]]
    return report
