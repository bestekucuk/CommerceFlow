"""Puts products.json into the catalog, with prices and stock. Safe to run again: what exists stays as it is.

Called by seed.sh, which provides TOKEN_URL, CLIENT_ID and CLIENT_SECRET (temporary staff client).
"""
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

PRODUCT = os.environ.get("PRODUCT_URL", "http://127.0.0.1:8081")
PRICING = os.environ.get("PRICING_URL", "http://127.0.0.1:8086")
INVENTORY = os.environ.get("INVENTORY_URL", "http://127.0.0.1:8083")
FIRST_VERSION = 0  # of a stock record nobody has changed
EVENT_WAIT_S = 120  # stock records appear after ProductCreated went through Debezium and Kafka

token_until = 0.0
token = ""


def staff_token():
    global token, token_until
    if time.monotonic() >= token_until:
        form = {"grant_type": "client_credentials", "client_id": os.environ["CLIENT_ID"], "client_secret": os.environ["CLIENT_SECRET"]}
        with urllib.request.urlopen(os.environ["TOKEN_URL"], urllib.parse.urlencode(form).encode(), timeout=30) as r:
            body = json.load(r)
        token, token_until = body["access_token"], time.monotonic() + body["expires_in"] / 2
    return token


def call(method, url, body=None, headers=None, ok=(200, 201)):
    """(status, body, ETag); any other status than ok ends the script."""
    request = urllib.request.Request(url, method=method, headers=dict(headers or {}))
    if body is not None:
        request.data = json.dumps(body).encode()
        request.add_header("Content-Type", "application/json")
        request.add_header("Authorization", "Bearer " + staff_token())
    try:
        with urllib.request.urlopen(request, timeout=30) as r:
            status, text, etag = r.status, r.read(), r.headers.get("ETag")
    except urllib.error.HTTPError as e:
        status, text, etag = e.code, e.read(), None
    if status in (502, 503, 504):
        raise ConnectionError(f"{method} {url}: {status}")
    if status not in ok:
        sys.exit(f"{method} {url}: {status} {text.decode(errors='replace')[:300]}")
    return status, json.loads(text) if text else None, etag


def existing_skus():
    skus, cursor = set(), None
    while True:
        page = call("GET", f"{PRODUCT}/v1/products?limit=100" + (f"&cursor={urllib.parse.quote(cursor)}" if cursor else ""))[1]
        skus.update(s["sku"] for p in page["items"] for s in p["skus"])
        cursor = page["nextCursor"]
        if not cursor:
            return skus


def main():
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "products.json"), encoding="utf-8") as f:
        products = json.load(f)
    known, created, priced, stocked = existing_skus(), 0, 0, 0
    # the store shows the newest first: the first entry of the file is created last
    for p in reversed(products):
        if p["skus"][0]["sku"] in known:
            continue
        call("POST", f"{PRODUCT}/v1/products", {k: p[k] for k in ("name", "description", "brand", "seller", "imageUrl", "skus")})
        created += 1
    for p in products:
        for sku in (s["sku"] for s in p["skus"]):
            if call("GET", f"{PRICING}/v1/prices/{sku}", ok=(200, 404))[0] == 404:
                call("PUT", f"{PRICING}/v1/prices/{sku}", {"amountMinor": p["priceTry"] * 100, "currency": "TRY"})
                priced += 1
    deadline = time.monotonic() + EVENT_WAIT_S
    for p in products:
        for sku in (s["sku"] for s in p["skus"]):
            while True:
                status, item, etag = call("GET", f"{INVENTORY}/v1/stock/{sku}", ok=(200, 404))
                if status == 200:
                    break
                if time.monotonic() > deadline:
                    sys.exit(f"no stock record for {sku}: do the outbox connectors run (smoke.sh)?")
                time.sleep(2)
            # only untouched records: a sold-out or counted item keeps its number
            if item["onHand"] == 0 and item["version"] == FIRST_VERSION:
                call("PUT", f"{INVENTORY}/v1/stock/{sku}/on-hand", {"onHand": p["stock"]}, {"If-Match": etag})
                stocked += 1
    print(f"{len(products)} products in the file: {created} created, {priced} prices and {stocked} stock counts set")


if __name__ == "__main__":
    # a small server may answer late while it is busy; every step first looks at what is already there
    for attempts_left in range(9, -1, -1):
        try:
            main()
            break
        except OSError as e:  # timeouts, refused and dropped connections
            if attempts_left == 0:
                sys.exit(f"the services do not answer: {e}")
            print(f"no answer ({e}), going on in 10 s", flush=True)
            time.sleep(10)
