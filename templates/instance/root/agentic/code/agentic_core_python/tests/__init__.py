import sys
from pathlib import Path

# The wrapper's contributing implementations are owned by their Contexts.
agentic = Path(__file__).resolve().parents[3]
for context in ("continuity", "mailbox", "input", "runtime", "cognition", "prompt", "decision"):
    sys.path.insert(0, str(agentic / context / "code" / "agentic_core_python"))
