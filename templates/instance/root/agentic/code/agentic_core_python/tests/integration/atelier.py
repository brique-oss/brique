"""Readiness of the Atelier fixture shared by simulated and real scenarios."""

from .driver import DriverError

ATELIER = "/root/atelier/validation_agentic"


async def start_atelier(driver):
    # The fixture wrapper is owned by the parent Context and serves its children.
    # Start it explicitly so a test can run alone against a cold engine.
    params = {"name": "validation_tools"}
    try:
        await driver.call(ATELIER, "wrapper.start", "execution", params, timeout=60)
    except DriverError as error:
        if error.reason != "context_unreachable":
            raise
        await driver.call("/root", "context.start", "control", {"child": "atelier"})
        await driver.call(ATELIER, "wrapper.start", "execution", params, timeout=60)
