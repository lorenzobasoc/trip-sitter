from datetime import datetime

from app.db import Base, SessionLocal, User, engine

Base.metadata.drop_all(engine)
Base.metadata.create_all(engine)
with SessionLocal() as db:
    db.add_all([User(name="Ada", created_at=datetime(2026, 1, 1, 10, 0, 0)),
                User(name="Linus", created_at=datetime(2026, 1, 1, 10, 0, 0))])
    db.commit()
