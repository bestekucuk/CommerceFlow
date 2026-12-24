# CommerceFlow on one server

Puts the whole system on one internet-facing Linux server with HTTPS (CF-095,
[ADR-0018](../../docs/adr/0018-demo-site-on-one-server.md)). It is a **demo site**: the payment
provider and the carrier are fake, and mails stay in a mail catcher on the server.

| Address | What |
|---|---|
| `https://<domain>` | store |
| `https://admin.<domain>` | back office (staff accounts only) |
| `https://auth.<domain>` | sign-in pages (Keycloak; its admin console is not public) |

## What you need

- A server with Ubuntu 24.04, 2 processor cores, **at least 8 GB memory (12 GB is better)** and
  50 GB disk. ARM and x86 both work.
- A domain whose three names above point to the server. Free: a DuckDNS name (`myshop.duckdns.org`);
  its sub-names (`admin.`, `auth.`) work without extra setup.

## Setup

1. **Create the server.** Open the TCP ports 80 and 443 (and UDP 443) to the internet in the
   provider's firewall. Leave everything else closed except SSH (22).
2. **Point the domain** to the server's public IPv4 address.
3. **Install the tools** on the server (then sign out and in again):

   ```bash
   sudo apt-get update && sudo apt-get install -y docker.io docker-compose-v2 docker-buildx git openssl curl python3
   sudo usermod -aG docker "$USER"
   ```

   With 8 GB memory also add swap:

   ```bash
   sudo fallocate -l 4G /swapfile && sudo chmod 600 /swapfile && sudo mkswap /swapfile && sudo swapon /swapfile && echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
   ```

4. **Install CommerceFlow:**

   ```bash
   git clone https://github.com/bestekucuk/CommerceFlow.git && cd CommerceFlow
   bash infrastructure/production/deploy.sh myshop.duckdns.org
   ```

   It creates `.env` with random passwords, builds the images one after the other, prepares the
   databases, starts everything and checks the site. The first run can take up to an hour.
5. **Create your staff account** (the one-time password is shown once):

   ```bash
   bash infrastructure/production/create-staff.sh you@example.com
   ```

   Then sign in at `https://admin.<domain>` and add products, prices and stock.
6. **Fill the store with the demo catalog** (optional; needs no account and can be repeated):

   ```bash
   bash infrastructure/demo-catalog/seed.sh
   ```

   See [`infrastructure/demo-catalog`](../demo-catalog/README.md).

## Azure for Students (no payment card)

The offer gives 100 USD for up to 12 months to full-time students of 18 or older with a school e-mail
address. Without a card nothing can be charged: when the credit is used up, the server is switched off.

1. Sign up at <https://azure.microsoft.com/free/students>. Do not upgrade to pay-as-you-go.
2. See which regions you may use: portal → **Policy** → **Assignments** → "Allowed resource
   deployment regions" → **Parameters**.
3. **Create a virtual machine** in one of them:

   | Field | Value |
   |---|---|
   | Image | Ubuntu Server 24.04 LTS (ARM64 for a size with `p` in its name, else x64) |
   | Size | `B2ps_v2` (ARM) or `B2as_v2`: 2 cores, 8 GB. Not smaller: the system does not fit |
   | Sign-in | SSH public key; keep the downloaded `.pem` file private |
   | Open ports | HTTP (80), HTTPS (443), SSH (22; afterwards limit it to your own address) |
   | System disk | 64 GB, Standard SSD |
   | Public IP | static, so that the domain stays right after a stop |
   | Auto-shutdown | on, for example at 23:00 |

4. Continue with step 2 of [Setup](#setup), including the swap file.

**Make the credit last.** The machine costs about 0.07 to 0.09 USD an hour (price list of
2026-12-23), so running without a break uses up the credit in about six weeks. **Stop** it in the
portal when nobody needs the site; only the state "Stopped (deallocated)" ends the hourly price,
`sudo poweroff` does not. Disk and address cost a few USD a month even then. After a start the site
comes back by itself within several minutes. Set a budget alert under **Cost Management**.

## Update

```bash
git pull && bash infrastructure/production/deploy.sh
```

The site stays up except for the seconds in which a changed service restarts. New roles in the
Keycloak realm file are not applied to an existing realm; addresses and clients are.

## Operate

| Need | Command (in the repository folder on the server) |
|---|---|
| State | `docker compose ps` |
| Check the site | `bash infrastructure/production/smoke.sh` |
| Logs | `docker compose logs --tail 100 order-service` |
| Stop, start | `docker compose stop`, `docker compose start` |
| Internal pages | from your computer: `ssh -L 8025:localhost:8025 -L 8180:localhost:8180 <user>@<server>`, then http://localhost:8025 shows the caught mails |

Failed outbox connectors are restarted within about a minute (`connect-watch`).

### Backups

Every day all databases are dumped into the volume `backups`; the last 7 stay. They are on the
**same disk** as the data, so copy them away regularly, for example from your computer:

```bash
ssh <user>@<server> 'cd CommerceFlow && docker compose exec -T backup sh -c "cat \$(ls -1t /backups/*.gz | head -n 1)"' > commerceflow.sql.gz
```

The file holds customer data and password hashes: keep it private. `.env` is not in it; keep a copy
of that file in a password manager. `restore-test.sh` proves that a backup can be loaded, without
touching the running site.

## Known limits

- One server: when it is down, the site is down. No target for data loss is agreed (CF-027);
  with the daily dump up to a day can be lost.
- Each visitor may send about 20 requests a second, and in the store 20 orders, quotes or profile
  changes a minute (`nginx.conf` of the web apps). The sign-in pages have no such limit: Keycloak
  slows down password guessing, but not mass registration.
- Registration does not verify the e-mail address, and there is no "forgot password".
- Monitoring is off to save memory: `docker compose --profile monitoring up -d` starts the containers.
  The services still send no traces on the server.

## How it is checked

`.github/workflows/production-setup.yml` runs `deploy.sh` on an empty ARM machine, then the smoke
test, the whole E2E suite, a second `deploy.sh` and a backup with restore.
