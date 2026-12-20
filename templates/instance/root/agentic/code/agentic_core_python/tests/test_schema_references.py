# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import unittest

from substrate.schemas import provider_schema, schema_reference


class SchemaReferences(unittest.TestCase):
    def test_local_references_are_resolved_in_the_owning_context(self):
        for context in ("memory", "requirement"):
            owner = f"/root/agentic/{context}/schema/{context}_candidate"
            self.assertEqual(schema_reference("element_ref", owner), f"/root/agentic/{context}/schema/element_ref")
        with self.assertRaises(FileNotFoundError):
            schema_reference("element_ref")

    def test_cross_context_references_need_an_absolute_address(self):
        owner = "/root/agentic/decision/schema/pilot_output"
        reference = "/root/agentic/runtime/schema/wait_group"
        self.assertEqual(schema_reference(reference, owner), reference)
        with self.assertRaises(FileNotFoundError):
            schema_reference("wait_group", owner)
        output = provider_schema(owner, style="optional")
        expected = output["properties"]["wait_group"]["properties"]["expected"]
        self.assertEqual(expected["type"], "array")
        self.assertIn("ref", expected["items"]["properties"])
