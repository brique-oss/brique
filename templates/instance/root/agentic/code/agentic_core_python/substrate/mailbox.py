from typing import Dict, Any, Optional

from .cas import update_matter
from .errors import ConsistencyError, InvalidRequest
from .states import find_entry


def _accepted(journal, message_id: str) -> Optional[Dict[str, Any]]:
    """The message already accepted in the journal under this id, or None. A follow-up line that carries the id is a contradiction."""
    if not journal.has(message_id):
        return None
    found = journal.message(message_id)
    if found is None:
        raise ConsistencyError("the message id is already used by a follow-up line of the journal", details={"message_id": message_id})
    return found


def _matching_group(runtime_state: Dict[str, Any], message: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    """The unique active wait group with an unresolved expected item matching the message correlation."""
    correlation = message.get("correlation") or {}
    matches = []
    for group in runtime_state.get("active_wait_groups", []):
        if group.get("status") != "waiting":
            continue
        received_refs = {r.get("expected_ref") for r in group.get("received", [])}
        hits = 0
        for item in group.get("expected", []):
            wanted = item.get("correlation") or {}
            if item.get("ref") in received_refs or not wanted:
                continue
            if all(correlation.get(k) == v for k, v in wanted.items()):
                hits += 1
        if hits > 1:
            raise InvalidRequest("correlation matches several expected items of one wait group", details={"wait_group_id": group.get("id")})
        if hits == 1:
            matches.append(group)
    if len(matches) > 1:
        raise InvalidRequest("correlation matches more than one active wait group")
    return matches[0] if matches else None


async def _consume(port, cid, ids, message_id: str) -> None:
    def remove(f):
        if find_entry(f["entries"], message_id) is None:
            return None, None
        f["entries"] = [x for x in f["entries"] if x["message_id"] != message_id]
        return f, None
    await update_matter(port, ids.mailbox, remove, continuity_id=cid, schema="mailbox")
