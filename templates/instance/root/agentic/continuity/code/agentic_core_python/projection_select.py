from __future__ import annotations

from typing import Any, Dict, List, Optional

from substrate.continuity_store import size_of
from substrate.errors import InvalidRequest
from substrate.ids import check_continuity_id
from substrate.kinds import BUDGET_PROTECTED_KINDS, PINNED_KINDS
from substrate.port import resolve_params
from substrate.schemas import validate_value


# <brique:capacity name="projection.select">
# <brique:section id="#root">
async def projection_select(runtime, params):
    params = await resolve_params(params)
    cid = check_continuity_id(params.get("continuity_id"))
    definition = params.get("effective_projection")
    validate_value("projection_definition", definition)
    groups, sizes, budget = params.get("sources"), params.get("sizes"), params.get("budget")
    if not isinstance(groups, list) or any(not isinstance(group, (list, tuple)) or len(group) != 2 or not isinstance(group[0], str) or not isinstance(group[1], list) for group in groups):
        raise InvalidRequest("sources must be ordered continuity/message pairs")
    if not isinstance(sizes, dict) or any(type(size) is not int or size < 0 for size in sizes.values()):
        raise InvalidRequest("sizes must be non-negative integer message sizes")
    if budget is not None and (type(budget) is not int or budget <= 0):
        raise InvalidRequest("budget must be a positive integer")
    # <brique:section id="#select_messages">
    selected = [(g, select([m for m in msgs if m["kind"] not in PINNED_KINDS], definition)) for g, msgs in groups]
    # <brique:section id="#fit_budget">
    selected, omitted = apply_budget(selected, budget, sizes, cid)
    return {"messages": [[g, msgs] for g, msgs in selected], "omitted_count": omitted}
# </brique:capacity>


def _as_list(value: Any) -> Optional[List[Any]]:
    if value is None:
        return None
    return list(value) if isinstance(value, (list, tuple)) else [value]


def select(messages: List[Dict[str, Any]], d: Dict[str, Any]) -> List[Dict[str, Any]]:
    """Filter, select and order by canonical seq. No interpretation of the content.

    The sources are already in seq order (journal order), so nothing is sorted. The messages returned are the shared ones
    of the in-memory continuity: the caller copies what it keeps (see run), after the limit and the budget.
    """
    include, exclude = d.get("include_kinds"), set(d.get("exclude_kinds") or [])
    senders, targets, ids = _as_list(d.get("from")), _as_list(d.get("to")), d.get("message_ids")
    wanted_corr = d.get("correlation") or {}
    out = []
    # <brique:section id="#filter">
    # <brique:section id="#order">
    for m in messages:
        if include and m["kind"] not in include:
            continue
        if m["kind"] in exclude:
            continue
        if senders is not None and m.get("from") not in senders:
            continue
        if targets is not None and m.get("to") not in targets:
            continue
        if d.get("min_seq") is not None and m["seq"] < d["min_seq"]:
            continue
        if d.get("max_seq") is not None and m["seq"] > d["max_seq"]:
            continue
        if ids and m["id"] not in ids:
            continue
        corr = m.get("correlation") or {}
        if any(corr.get(k) != v for k, v in wanted_corr.items()):
            continue
        out.append(m)
    # <brique:section id="#select">
    limit, selection = d.get("limit"), d.get("selection") or "all"
    if limit is not None and selection == "first":
        out = out[:limit]
    elif limit is not None:             # all (limited) and last both keep the most recent
        out = out[-limit:] if limit else []
    return out


def apply_budget(selected, budget, sizes=None, own_cid=None):
    """Reduce the selection deterministically: drop the oldest messages until the size fits (a protected kind is counted, never dropped).

    The size of a retained message is the one computed once when it entered the in-memory continuity.
    """
    if budget is None:
        return selected, 0
    selected = [(g, list(msgs)) for g, msgs in selected]

    def size_of_message(group: str, m: Dict[str, Any]) -> int:
        key = m["id"] if group == own_cid else f"{group}\0{m['id']}"
        known = (sizes or {}).get(key)
        return known if known is not None else size_of(m)

    candidates = sorted((m["seq"], i, j) for i, (_, msgs) in enumerate(selected) for j, m in enumerate(msgs))
    # <brique:section id="#measure">
    total = sum(size_of_message(g, m) for g, msgs in selected for m in msgs)
    dropped = set()
    # <brique:section id="#reduce">
    for seq, i, j in candidates:
        if total <= budget:
            break
        if selected[i][1][j].get("kind") in BUDGET_PROTECTED_KINDS:
            continue                                          # the summary of a succession stays: the reduction goes on with the next oldest
        dropped.add((i, j))
        total -= size_of_message(selected[i][0], selected[i][1][j])
    kept = [(g, [m for j, m in enumerate(msgs) if (i, j) not in dropped]) for i, (g, msgs) in enumerate(selected)]
    return kept, len(dropped)
