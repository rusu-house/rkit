"""Use the isolated, authenticated CLI only when an experiment explicitly requests it."""
from journal import parse_json
from trial import command, environment


def version_info(home):
    env = environment(home)
    login = command(["codex", "login", "status"], home, env)
    if "Logged in using ChatGPT" not in login.stdout+login.stderr:
        raise RuntimeError("Use a CLI logged in through ChatGPT")
    return command(["codex", "--version"], home, env).stdout.strip()


def response(raw):
    try:
        return parse_json(raw)
    except (ValueError, RecursionError):
        return None
