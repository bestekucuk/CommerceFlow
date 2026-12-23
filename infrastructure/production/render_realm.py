"""Writes the Keycloak realm for this server: the committed realm with the server's addresses
instead of the localhost ones. Usage: python3 render_realm.py <domain> <output directory>"""

import json
import pathlib
import sys

domain, out = sys.argv[1], pathlib.Path(sys.argv[2])
source = pathlib.Path(__file__).parents[1] / "keycloak" / "realm-commerceflow.json"
realm = json.loads(source.read_text(encoding="utf-8"))
origins = {"storefront-web": f"https://{domain}", "admin-web": f"https://admin.{domain}"}

for client in realm["clients"]:
    origin = origins[client["clientId"]]  # a new client must be added here on purpose
    client["baseUrl"] = f"{origin}/"
    client["redirectUris"] = [f"{origin}/auth/callback", f"{origin}/auth/silent"]
    client["webOrigins"] = [origin]
    client["attributes"]["post.logout.redirect.uris"] = f"{origin}/"

text = json.dumps(realm, indent=2)
if "//localhost" in text:
    sys.exit("the realm still contains a localhost address")
out.mkdir(parents=True, exist_ok=True)
(out / "realm-commerceflow.json").write_text(text, encoding="utf-8")
for client in realm["clients"]:
    (out / f"client-{client['clientId']}.json").write_text(json.dumps(client), encoding="utf-8")
