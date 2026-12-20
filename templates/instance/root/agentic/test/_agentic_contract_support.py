"""Shared preconditions for the Agentic Capacity contracts."""

async def configure_experiment(self):
    pilot_descriptor = {
        "objective": {"name": "pilot_default", "type": "pilot_definition"},
        "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
        "brique": {"substance_mode": "brique", "substance_type": "text"},
    }
    framework_descriptor = {
        "objective": {"name": "pilot_framework", "type": "framework"},
        "functional": {"format": "text"},
        "brique": {"substance_mode": "brique", "substance_type": "text"},
    }
    await self.port.matter_create("pilot_default", pilot_descriptor, {}, context="/root/agentic")
    await self.port.matter_create("pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt")
    revision = self.engine.next_revision()
    self.engine.structures[("/root/agentic", "continuities")] = {
        "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
    }


async def seed_mailbox(self):
    await self.wrapper.call("/root/agentic/continuity/continuity.create", {
        "continuity_id": "c1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"}, "initial_intention": "goal",
    })
    journal = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
    journal.extend([
        journal_message(2, "m1", content="first"),
        journal_message(3, "m2", content="second"),
    ])
    self.engine.matters[("/root/agentic", "mailbox_c1")]["content"]["entries"] = [
        {"message_id": "m1", "priority": "normal", "status": "claimed", "claimed_by": "R1"},
        {"message_id": "m2", "priority": "normal", "status": "pending"},
    ]
    self.engine.matters[("/root/agentic", "runtime_c1")]["content"].update(status="running", run_id="R1", current_message_id="m1")
    await self.engine.stop_wrapper(self.wrapper)
    self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)


def journal_message(seq, identifier, kind="user", content="x", sender="user:1"):
    return {
        "id": identifier, "seq": seq, "from": sender, "to": "continuity:c1", "kind": kind,
        "content": content, "created_at": "2026-01-01T00:00:00Z", "correlation": {},
    }
