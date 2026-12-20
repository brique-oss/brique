from __future__ import annotations

from wrapper.errors import CapacityCallError

from support import Port, record_tool_call
from world_data import ORDERS

CAP = "world.get_order"


# <brique:capacity name="world.get_order">
# <brique:section id="#root">
async def world_get_order(runtime, params: dict) -> dict:
    await record_tool_call(Port(runtime, CAP), CAP, params, "done")
    order_id = str(params.get("order_id", "")).strip().upper()
    if not order_id:
        raise CapacityCallError("invalid", "order_id is required", {"reason": "missing_order_id"})
    if order_id not in ORDERS:
        raise CapacityCallError("not_found", f"order {order_id} not found", {"reason": "order_not_found"})   # a business answer, said as such
    return {"order": ORDERS[order_id]}
# </brique:capacity>
