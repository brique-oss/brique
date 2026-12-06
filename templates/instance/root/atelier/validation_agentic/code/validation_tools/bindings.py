from __future__ import annotations

import functools

from tools import (
    commandes_rechercher,
    expedition_suivre,
    reclamation_preparer,
    remboursement_evaluer,
    remboursement_executer,
    stock_verifier,
)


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
