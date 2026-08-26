#!/usr/bin/env python3
"""Distil a real backtest result into the landing page's demo reel.

The landing page loops a recording of the three example agents so a visitor
sees the product working within a second of arriving, with no backend running.
A full result is ~3 MB of equity points and reasoning, which is far too much to
ship to a landing page, so this reduces it to a few dozen frames.

Everything in the output is real — real prices, real fills, real reasoning. It
is a recording, not a simulation, and the page says so.

    python3 scripts/make_demo_reel.py <result.json> > frontend/src/demo/reel.json
"""

from __future__ import annotations

import json
import sys

FRAMES = 90
REASONING_PER_AGENT = 14


def downsample(points: list, count: int) -> list:
    """Evenly sample a series, always keeping the first and last point.

    Keeping the endpoints matters: the last equity value is the result, and
    dropping it would make the reel disagree with the headline number.
    """
    if len(points) <= count:
        return points
    step = (len(points) - 1) / (count - 1)
    return [points[min(len(points) - 1, round(i * step))] for i in range(count)]


def build(result: dict) -> dict:
    agents = result["agents"]
    baseline = result["baseline"]
    starting = result["starting_cash"]

    # One shared timeline so every series lines up frame for frame.
    frames = downsample(baseline["equity_curve"], FRAMES)
    timeline = [p["ts"] for p in frames]

    def series_for(agent: dict) -> list[float]:
        curve = {p["ts"]: p["equity"] for p in agent["equity_curve"]}
        out, last = [], starting
        for ts in timeline:
            last = curve.get(ts, last)
            out.append(round(last, 2))
        return out

    # Reasoning worth showing: decisions that actually did something. A reel of
    # an agent repeatedly declining to trade would be accurate and dull.
    def reasoning_for(agent: dict) -> list[dict]:
        acted = [
            e for e in agent["reasoning"]
            if any(a != "hold" for a in e.get("actions") or []) or (e.get("rejections") or [])
        ]
        picked = downsample(acted, REASONING_PER_AGENT)
        return [
            {
                "ts": e["ts"],
                "thesis": e["thesis"],
                "explanation": e["explanation"][:210],
                "actions": (e.get("actions") or [])[:2],
                "rejections": (e.get("rejections") or [])[:1],
                "used_llm": e.get("used_llm", False),
                "model": e.get("model"),
            }
            for e in picked
        ]

    return {
        "recorded": True,
        "source_session": result["session_id"],
        "symbols": result["symbols"],
        "interval": result["interval"],
        "from_ts": result["from_ts"],
        "to_ts": result["to_ts"],
        "bars": result["bars"],
        "starting_cash": starting,
        "timeline": timeline,
        "agents": [
            {
                "name": a["agent_name"],
                "strategy": a["strategy"],
                "equity": series_for(a),
                "final_return": a["metrics"]["total_return"],
                "max_drawdown": a["metrics"]["max_drawdown"],
                "trades": a["metrics"]["num_trades"],
                "agent_vs_agent": a["agent_vs_agent_fills"],
                "halted": any(code == "max_drawdown" for code, _ in a["rejection_counts"]),
                "reasoning": reasoning_for(a),
                # Fills drive the markers on the price line.
                "fills": [
                    {"ts": f["ts"], "side": f["side"], "price": round(f["price"], 2),
                     "qty": round(f["qty"], 6), "symbol": f["symbol"], "vs_agent": f["vs_agent"]}
                    for f in downsample(a["fills"], 26)
                ],
            }
            for a in agents
        ],
        "baseline": {
            "name": baseline["agent_name"],
            "equity": series_for(baseline),
            "final_return": baseline["metrics"]["total_return"],
        },
    }


def main() -> int:
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    with open(sys.argv[1]) as f:
        result = json.load(f)
    json.dump(build(result), sys.stdout, separators=(",", ":"))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
