"""Use the isolated, authenticated CLI only when an experiment explicitly requests it."""
import json

from trial import command, environment


def version_info(home):
    env = environment(home)
    login = command(["codex", "login", "status"], home, env)
    if "Logged in using ChatGPT" not in login.stdout+login.stderr:
        raise RuntimeError("Use a CLI logged in through ChatGPT")
    return command(["codex", "--version"], home, env).stdout.strip()


def response(raw):
    def unique(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise ValueError("duplicate field")
        return obj

    def invalid(value):
        raise ValueError("invalid constant")

    try:
        return json.loads(raw, object_pairs_hook=unique, parse_constant=invalid)
    except (ValueError, RecursionError):
        return None
