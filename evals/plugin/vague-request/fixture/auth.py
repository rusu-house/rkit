import hashlib

USERS = {"alice": hashlib.sha256(b"wonderland").hexdigest()}


def login(name, password):
    digest = hashlib.sha256(password.encode()).hexdigest()
    if USERS.get(name) == digest:
        return {"user": name}
    return None
