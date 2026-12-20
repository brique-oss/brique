from typing import Dict, Any

from .cas import patch_structure, update_matter
from .errors import NotFound
from .ids import STRUCTURE_ID
from .states import structure_reference

CURSORS = "reading_cursors"

async def _clean_structure(port, ids) -> None:
    reference = structure_reference(ids.continuity)
    try:
        await patch_structure(port, STRUCTURE_ID,
                              lambda f: [{"op": "remove", "path": ["functional", "items"], "value": reference}] if reference in f.get("items", []) else [])
    except NotFound:
        return   # the canonical Structure does not exist: nothing to clean


async def _clean_cursors(port, cid: str) -> None:
    """No reading cursor outlives the conversation it names (before the header goes, so that a rerun finishes the cleaning). Nothing is written when
    the Matter does not exist or holds no cursor of this continuity."""
    if not await port.matter_exists(CURSORS):
        return

    def drop(state: Dict[str, Any]):
        kept = [c for c in state.get("cursors", []) if c.get("lineage_id") != cid]
        if len(kept) == len(state.get("cursors", [])):
            return None, 0
        state["cursors"] = kept
        return state, 0
    try:
        await update_matter(port, CURSORS, drop, continuity_id=CURSORS, schema="reading")
    except NotFound:
        return                                           # deleted meanwhile: nothing left to clean
