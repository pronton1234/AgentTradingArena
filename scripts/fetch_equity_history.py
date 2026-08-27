#!/usr/bin/env python3
"""Fetch daily equity bars for backtests and duels.

    python scripts/fetch_equity_history.py AAPL MSFT

Yahoo's chart endpoint rather than Stooq, which the platform's own fetcher
uses: Stooq now answers with a JavaScript proof-of-work challenge instead of a
CSV, so `History.fetchEquity` no longer works and this is the replacement.

Writes the same shape the engine's CSV loader expects, which is the format the
crypto files are already in.
"""

from __future__ import annotations

import csv
import json
import sys
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CHART = "https://query1.finance.yahoo.com/v8/finance/chart/{symbol}?range={range}&interval=1d"

# Yahoo refuses a request with no browser-shaped user agent.
HEADERS = {"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)"}


def fetch(symbol: str, span: str = "10y") -> list[dict]:
    url = CHART.format(symbol=symbol, range=span)
    request = urllib.request.Request(url, headers=HEADERS)
    with urllib.request.urlopen(request, timeout=60) as response:
        payload = json.load(response)

    result = payload["chart"]["result"][0]
    stamps = result["timestamp"]
    quote = result["indicators"]["quote"][0]

    bars = []
    for i, ts in enumerate(stamps):
        row = {k: quote[k][i] for k in ("open", "high", "low", "close", "volume")}
        # A holiday or a halt leaves nulls. A bar with no close is not a bar,
        # and carrying one into a backtest would put a hole in every indicator
        # that touches it.
        if any(v is None for v in row.values()):
            continue
        bars.append({
            "date": datetime.fromtimestamp(ts, timezone.utc).strftime("%Y-%m-%d"),
            **row,
        })
    return bars


def write(symbol: str, bars: list[dict]) -> Path:
    path = ROOT / "data" / f"{symbol}-1d.csv"
    with path.open("w", newline="") as f:
        writer = csv.writer(f)
        writer.writerow(["Date", "Open", "High", "Low", "Close", "Volume"])
        for bar in bars:
            writer.writerow([
                bar["date"], f"{bar['open']:.4f}", f"{bar['high']:.4f}",
                f"{bar['low']:.4f}", f"{bar['close']:.4f}", int(bar["volume"]),
            ])
    return path


def main() -> int:
    symbols = sys.argv[1:] or ["AAPL"]
    for symbol in symbols:
        bars = fetch(symbol)
        if len(bars) < 300:
            print(f"  {symbol}: only {len(bars)} bars — too few for a duel", file=sys.stderr)
            return 1
        path = write(symbol, bars)
        print(f"  {symbol}: {len(bars)} bars, {bars[0]['date']} to {bars[-1]['date']} -> {path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
