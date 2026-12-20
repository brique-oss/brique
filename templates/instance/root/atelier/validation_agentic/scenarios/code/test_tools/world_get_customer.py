from __future__ import annotations

from wrapper.errors import CapacityCallError

from support import Port, record_tool_call
from world_data import CUSTOMERS

CAP = "world.get_customer"


# <brique:capacity name="world.get_customer">
# <brique:section id="#root">
async def world_get_customer(runtime, params: dict) -> dict:
    await record_tool_call(Port(runtime, CAP), CAP, params, "done")
    customer_id = str(params.get("customer_id", "")).strip().upper()
    if not customer_id:
        raise CapacityCallError("invalid", "customer_id is required", {"reason": "missing_customer_id"})
    if customer_id not in CUSTOMERS:
        raise CapacityCallError("not_found", f"customer {customer_id} not found", {"reason": "customer_not_found"})   # a business answer, said as such
    return {"customer": CUSTOMERS[customer_id]}
# </brique:capacity>
