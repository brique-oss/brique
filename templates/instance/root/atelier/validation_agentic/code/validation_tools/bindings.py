from __future__ import annotations

import functools

import importlib.util
from pathlib import Path

THIS_DIR = Path(__file__).resolve().parent


def _load(rel_path, symbol):
    path = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(path.stem, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return getattr(module, symbol)


commandes_rechercher = _load("../../commerce/code/validation_tools/commandes_rechercher.py", "commandes_rechercher")
expedition_suivre = _load("../../logistique/code/validation_tools/expedition_suivre.py", "expedition_suivre")
stock_verifier = _load("../../logistique/code/validation_tools/stock_verifier.py", "stock_verifier")
reclamation_preparer = _load("../../support/code/validation_tools/reclamation_preparer.py", "reclamation_preparer")
remboursement_evaluer = _load("../../finance/code/validation_tools/remboursement_evaluer.py", "remboursement_evaluer")
remboursement_executer = _load("../../finance/reglement/code/validation_tools/remboursement_executer.py", "remboursement_executer")


def build_bindings(runtime):
    bind = functools.partial
    return {
        "capacities": {
            ("commerce", "commandes.rechercher"): bind(commandes_rechercher, runtime),
            ("logistique", "expedition.suivre"): bind(expedition_suivre, runtime),
            ("logistique", "stock.verifier"): bind(stock_verifier, runtime),
            ("support", "reclamation.preparer"): bind(reclamation_preparer, runtime),
            ("finance", "remboursement.evaluer"): bind(remboursement_evaluer, runtime),
            ("finance/reglement", "remboursement.executer"): bind(remboursement_executer, runtime),
        },
        "matters": {},
        "shutdown": [],
    }
