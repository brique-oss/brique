from __future__ import annotations

from wrapper.errors import CapacityCallError

from support import Port, record_tool_call

CAP = "test.fail"


# <brique:capacity name="test.fail">
# <brique:section id="#root">
async def test_fail(runtime, params: dict) -> dict:
    await record_tool_call(Port(runtime, CAP), CAP, params, "done")
    raise CapacityCallError(
        "internal",
        str(params.get("message") or "test.fail always fails"),
        {"reason": "test_failure"},
    )
# </brique:capacity>
