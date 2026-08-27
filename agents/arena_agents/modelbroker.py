"""How an agent reaches a language model.

Agent code never holds an API key and never opens a socket to a provider. It
calls `ask_model`, which posts back to the platform; the platform looks up the
key registered for that agent and makes the call.

That indirection is the whole security design for M3. Once agent code runs in a
sealed container with no network, the only outbound path is this one call to a
host we control — so a key cannot be exfiltrated by code that never sees it, and
usage can be metered and capped per agent.

It also means a user's key is stored once, by us, rather than pasted into
whatever their agent happens to do with it.
"""

from __future__ import annotations

import json
import logging
import os
import urllib.error
import urllib.request

from .contract import DecisionRequest

log = logging.getLogger(__name__)

# Where the platform's broker lives. Inside the sandbox this is the only host
# the network policy permits.
BROKER_URL = os.environ.get("ARENA_MODEL_BROKER_URL", "")
TIMEOUT_SECONDS = 25


def ask(request: DecisionRequest, prompt: str, max_tokens: int = 300) -> str:
    """Ask the model registered for this agent. Returns "" if unavailable.

    Never raises. An agent that crashes because a model call failed is an agent
    that forfeits its turn over someone else's outage, so every failure here
    becomes an empty string the caller is documented to handle.
    """
    prompt = (prompt or "").strip()
    if not prompt:
        return ""

    if not BROKER_URL:
        return _ask_directly(request, prompt, max_tokens)

    payload = json.dumps({
        "session_id": request.session_id,
        "agent_id": request.agent_id,
        "prompt": prompt[:8000],
        "max_tokens": max(1, min(max_tokens, 1024)),
    }).encode()

    try:
        http = urllib.request.Request(
            BROKER_URL,
            data=payload,
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(http, timeout=TIMEOUT_SECONDS) as response:
            body = json.load(response)
        return str(body.get("text", ""))
    except urllib.error.HTTPError as e:
        log.warning("model broker returned %s", e.code)
    except Exception as exc:
        log.warning("model broker unreachable: %s", exc)
    return ""


def _ask_directly(request: DecisionRequest, prompt: str, max_tokens: int) -> str:
    """Fallback for local development, when no broker is configured.

    Uses the ambient ANTHROPIC_API_KEY. This path does not exist in the sandbox,
    where there is no network and no key — it is here so someone can run and
    debug an agent on their own machine without standing up the platform.
    """
    model = (request.config or {}).get("model") or "claude-sonnet-5"
    try:
        from .llm import get_model

        chat = get_model(model)
        if chat is None:
            return ""
        from langchain_core.messages import HumanMessage

        reply = chat.invoke([HumanMessage(content=prompt)])
        content = getattr(reply, "content", "")
        if isinstance(content, list):
            # Some providers return content blocks rather than a plain string.
            return "".join(part.get("text", "") for part in content if isinstance(part, dict))[:4000]
        return str(content)[:4000]
    except Exception as exc:
        log.warning("direct model call failed: %s", exc)
        return ""
