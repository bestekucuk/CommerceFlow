"""Registers the event schemas of contracts/events, as infrastructure/scripts/register-schemas.ps1
does: shared types inlined at their first use, subject <topic>-<namespace>.<Record>, BACKWARD.
Usage: python3 register_schemas.py [registry url]"""

import json
import pathlib
import re
import sys
import urllib.error
import urllib.request

registry = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8090"
contracts = pathlib.Path(__file__).parents[2] / "contracts" / "events"
common = {}
for path in sorted((contracts / "common").glob("*.avsc")):
    schema = json.loads(path.read_text(encoding="utf-8"))
    common[f"{schema['namespace']}.{schema['name']}"] = schema


def expand(node, defined):
    if isinstance(node, str):
        if node in common and node not in defined:
            defined.add(node)
            return expand(common[node], defined)
        return node
    if isinstance(node, list):
        return [expand(item, defined) for item in node]
    if isinstance(node, dict):
        if "namespace" in node and "name" in node:
            defined.add(f"{node['namespace']}.{node['name']}")
        return {k: expand(v, defined) if k in ("type", "items", "values", "fields") else v for k, v in node.items()}
    return node


def call(method, path, body):
    request = urllib.request.Request(
        f"{registry}{path}", json.dumps(body).encode(), {"Content-Type": "application/vnd.schemaregistry.v1+json"}, method=method
    )
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


failed = False
for path in sorted(contracts.rglob("*.avsc")):
    if path.parent.name == "common":
        continue
    match = re.fullmatch(r"([A-Za-z]+)\.v(\d+)\.avsc", path.name)
    if not match:
        sys.exit(f"unexpected schema file name: {path.name}")
    record, major = match.groups()
    kind = "commands" if re.match(r"Reserve|Release|Authorize|Void", record) else "events"
    schema = json.loads(path.read_text(encoding="utf-8"))
    subject = f"cf.{path.parent.name}.{kind}.v{major}-{schema['namespace']}.{schema['name']}"
    try:
        call("PUT", f"/config/{subject}", {"compatibility": "BACKWARD"})
        body = {"schemaType": "AVRO", "schema": json.dumps(expand(schema, set()), separators=(",", ":"))}
        print(f"{subject}: id {call('POST', f'/subjects/{subject}/versions', body)['id']}")
    except urllib.error.HTTPError as error:
        failed = True
        print(f"{subject}: FAILED {error.read().decode()[:300]}", file=sys.stderr)
sys.exit(1 if failed else 0)
