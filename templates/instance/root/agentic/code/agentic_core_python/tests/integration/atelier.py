"""Readiness of the Atelier fixture shared by simulated and real scenarios."""

from .driver import VALIDATION

ATELIER = VALIDATION


async def start_atelier(driver):
    # The fixture wrapper is owned by the parent Context and serves its children.
    # Start it explicitly so a test can run alone against a cold engine.
    await driver.call(ATELIER, "wrapper.start", "execution", {"name": "validation_tools"}, timeout=60)
