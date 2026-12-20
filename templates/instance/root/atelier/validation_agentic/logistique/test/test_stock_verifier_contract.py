from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class StockVerifierContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/logistique/stock.verifier"
    INSTANCE_ROOT = Path(__file__).resolve().parents[4]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}}

    @covers({"id": "morphing:de3e4f340823", "description": "Un SKU devient un niveau de stock."})
    async def test_retourne_le_niveau_de_stock(self):
        stock = (await self.call({"sku": "bat-36"}))["stock"]
        self.assertEqual(stock, {"sku": "BAT-36", "quantite": 4, "disponible": True})

    @covers({"id": "failure:9a58be4c4c6e", "description": "Le SKU CTRL-9 simule une source temporairement indisponible."})
    async def test_source_temporairement_indisponible(self):
        response = await self.response({"sku": "CTRL-9"})
        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["code"], "unavailable")

