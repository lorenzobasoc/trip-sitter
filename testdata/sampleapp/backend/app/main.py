import os
from datetime import datetime, timezone

from fastapi import FastAPI
from pydantic import BaseModel

from app.db import Order, SessionLocal, User
from app.pricing import calcola_sconto

if not os.path.exists(os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), ".env")):
    raise RuntimeError("manca backend/.env")

app = FastAPI()


class Item(BaseModel):
    price: float


class Cart(BaseModel):
    items: list[Item]


def num(x: float):
    return int(x) if float(x).is_integer() else x


@app.get("/health")
def health():
    return {"ok": True}


@app.get("/users")
def users():
    with SessionLocal() as db:
        rows = db.query(User).order_by(User.name).all()
    return [
        {
            "id": u.id,
            "name": u.name,
            "created_at": u.created_at.strftime("%Y-%m-%dT%H:%M:%SZ"),
            "last_seen": datetime.now(timezone.utc).isoformat(),
        }
        for u in rows
    ]


@app.post("/checkout")
def checkout(cart: Cart):
    subtotal = sum(i.price for i in cart.items)
    discount = calcola_sconto(subtotal)
    total = subtotal - discount
    with SessionLocal() as db:
        db.add(Order(total=total))
        db.commit()
    return {"subtotal": num(subtotal), "discount": num(discount), "total": num(total)}
