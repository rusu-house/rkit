import json
import os


def load_config(path):
    with open(path) as f:
        data = json.load(f)
    data["timeout"] = int(data.get("timeout", 30))
    data["endpoint"] = os.environ.get("APP_ENDPOINT", data["endpoint"])
    return data
