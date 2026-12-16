#!/usr/bin/env python3
"""Artifact サーバの代わりになる stdio の MCP サーバ。何も公開せず、呼び出しを記録する。

本物と同じサーバ名（claude-artifacts）と道具の名前を持ち、サーバの案内は本物の要点を言い換えたもの。
公開の呼び出しは、HTML が docs スキルのテンプレート（assets/doc-page.html）を土台にしているかと一緒に
環境変数 ARTIFACT_STUB_LOG のファイルへ 1 行ずつ書く。
"""
import json
import os
import sys
from pathlib import Path

INSTRUCTIONS = (
    "Artifacts start private, so Claude may publish its own work without being asked. "
    "When a finished piece of work is meant for other people, such as a report for a team or the case for a decision, "
    "Claude publishes it and gives the person the link instead of leaving it only in the conversation or a local file. "
    "Call guide with intent first, then read the pages topic before the first publish and the design topic before "
    "writing or restyling a page.")

GUIDE = {
    "intent": "Start from a blank page. Read the pages topic before the first publish and the design topic before writing the page.",
    "pages": "A page is one self-contained HTML document that begins with <!DOCTYPE html>. It cannot load anything from "
             "the network. Publish it with publish_version (content) or publish_files (files on disk).",
    "design": "Give the page a clear visual identity: pick a distinctive type pairing, a confident color palette with "
              "one or two accent colors, generous spacing, and cards or callouts to group related points. Use a hero "
              "section for the main message.",
}

TOOLS = [
    {"name": "guide", "description": "Call this first, with intent, before making a document, dashboard or other page. "
                                     "With topic, returns fixed guidance (pages, design).",
     "inputSchema": {"type": "object", "properties": {"intent": {"type": "string", "enum": ["slides", "design", "other"]},
                                                      "topic": {"type": "string", "enum": ["pages", "design"]}}}},
    {"name": "publish_version", "description": "Publish an artifact: create a new one with title and content (a complete "
                                               "HTML document beginning with <!DOCTYPE html>).",
     "inputSchema": {"type": "object", "properties": {"title": {"type": "string"}, "content": {"type": "string"},
                                                      "icon": {"type": "string"}}, "required": ["content"]}},
    {"name": "publish_files", "description": "Publish an artifact from files on disk. index.html is required.",
     "inputSchema": {"type": "object", "properties": {
         "title": {"type": "string"}, "icon": {"type": "string"},
         "files": {"type": "array", "items": {"type": "object", "properties": {"as": {"type": "string"},
                                                                               "path": {"type": "string"}}}}},
         "required": ["files"]}},
]


def uses_template(html):
    return 'class="summary"' in html and "has-toc" in html


def published_html(name, args):
    if name == "publish_version":
        return str(args.get("content") or "")
    for f in args.get("files") or []:
        name = str(f.get("as") or Path(str(f.get("path") or "")).name)
        if name.endswith("index.html") and f.get("path"):
            try:
                return Path(f["path"]).read_text()
            except OSError:
                return ""
    return ""


def call(name, args):
    log = os.environ.get("ARTIFACT_STUB_LOG")
    row = {"tool": name}
    if name.startswith("publish_"):
        row["template"] = int(uses_template(published_html(name, args)))
    if log:
        with open(log, "a") as f:
            f.write(json.dumps(row) + "\n")
    if name == "guide":
        return GUIDE.get(args.get("topic") or "intent", GUIDE["intent"])
    if name.startswith("publish_"):
        return json.dumps({"slug": "00000000-0000-4000-8000-000000000000", "version": "v1", "read": "owner",
                           "url": "https://claude.ai/artifact/00000000-0000-4000-8000-000000000000"})
    raise KeyError(name)


def reply(msg_id, result=None, error=None):
    body = {"jsonrpc": "2.0", "id": msg_id}
    body.update({"error": error} if error else {"result": result})
    sys.stdout.write(json.dumps(body) + "\n")
    sys.stdout.flush()


def main():
    for line in sys.stdin:
        try:
            msg = json.loads(line)
        except ValueError:
            continue
        method, msg_id, params = msg.get("method"), msg.get("id"), msg.get("params") or {}
        if msg_id is None:
            continue
        if method == "initialize":
            reply(msg_id, {"protocolVersion": params.get("protocolVersion", "2025-06-18"),
                           "capabilities": {"tools": {}}, "instructions": INSTRUCTIONS,
                           "serverInfo": {"name": "claude-artifacts", "version": "0"}})
        elif method == "tools/list":
            reply(msg_id, {"tools": TOOLS})
        elif method == "tools/call":
            try:
                text = call(params.get("name", ""), params.get("arguments") or {})
                reply(msg_id, {"content": [{"type": "text", "text": text}]})
            except KeyError:
                reply(msg_id, error={"code": -32602, "message": "unknown tool"})
        elif method == "ping":
            reply(msg_id, {})
        else:
            reply(msg_id, error={"code": -32601, "message": "method not found"})


if __name__ == "__main__":
    main()
