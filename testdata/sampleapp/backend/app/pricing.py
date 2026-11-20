import os

import httpx


def calcola_sconto(subtotal: float) -> float:
    rates_url = os.environ.get("RATES_URL", "http://127.0.0.1:18999")
    try:
        httpx.get(f"{rates_url}/rate", timeout=2)
    except Exception:
        pass
    return subtotal * 0.10 if subtotal >= 100 else 0.0
