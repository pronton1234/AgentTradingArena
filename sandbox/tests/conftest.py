import json
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "sandbox"))

# The sandbox spawns a child interpreter, and it must be one that has
# arena_agents installed. In this repository that is the agents venv.
PYTHON = str(ROOT / "agents" / ".venv" / "bin" / "python")


@pytest.fixture(scope="session")
def python() -> str:
    if not Path(PYTHON).exists():  # pragma: no cover - depends on the checkout
        pytest.skip("the agents virtualenv is not built")
    return PYTHON


@pytest.fixture(scope="session")
def bundle() -> dict:
    """The same fixture every other language validates against."""
    return json.loads((ROOT / "schemas" / "fixtures" / "decision_request.json").read_text())


GOOD_AGENT = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say

def act(state: AgentState) -> AgentState:
    return {**say(state, "a quiet day"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act")
    g.add_edge("act", END)
    return g.compile()
'''
