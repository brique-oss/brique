import json
import unittest
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, RealEngine, covers


class CommandesRechercherContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/commerce/commandes.rechercher"
    INSTANCE_ROOT = Path(__file__).resolve().parents[4]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}}

    @covers(
        {"id": "morphing:70d35bac82e0", "description": "Un client devient la liste des commandes qu'un pilote peut ensuite lire avec matter.read."},
        {"id": "invariants:6681c7146f7f", "description": "La capacité ne retourne pas le contenu des commandes."},
    )
    async def test_retourne_uniquement_les_references_des_commandes(self):
        result = await self.call({"client_id": "c-17"})
        self.assertEqual(result["matter_ids"], ["commande_cmd-1042", "commande_cmd-2048"])
        self.assertEqual([sorted(item) for item in result["commandes"]], [["commande_id", "matter_context", "matter_id"]] * 2)
        self.assertNotIn("substance", str(result).lower())

    @covers({"id": "invariants:943383d2d923", "description": "Un client inconnu échoue explicitement."})
    async def test_client_inconnu_echoue_explicitement(self):
        response = await self.response({"client_id": "C-404"})
        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["code"], "not_found")


class CommandesLireDslContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/atelier/validation_agentic/commerce/commandes.lire"

    @covers(
        {"id": "morphing:e891b3348824", "description": "Des références de Matters deviennent les documents métier persistants correspondants."},
        {"id": "invariants:76125ea602c7", "description": "Chaque substance est lue par la capacité native matter.read."},
        {"id": "invariants:312ac092058c", "description": "Aucun contenu de commande n'est codé dans ce plan."},
    )
    async def test_lit_les_matters_demandes_dans_le_meme_ordre(self):
        engine = RealEngine()
        result = await engine.call_capacity(self.CAPACITY_REF, {
            "matter_ids": ["commande_cmd-2048", "commande_cmd-1042"],
        })

        self.assertEqual([item["matter_id"] for item in result["items"]], ["commande_cmd-2048", "commande_cmd-1042"])
        documents = [json.loads(item["data"]["bytes"]) for item in result["items"]]
        self.assertEqual([item["commande_id"] for item in documents], ["CMD-2048", "CMD-1042"])
        self.assertEqual([item["statut"] for item in documents], ["annulee", "expediee"])

