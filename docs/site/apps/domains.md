---
title: Domains
description: A domain for an app, its DNS record and its HTTPS certificate.
---

Each web service can have any number of domains. [Domains](dashboard:/apps/domains) lists every app's domains, trouble first. An app's own are under its **Domains** tab.

## Add a domain

1. At your DNS provider, add the record ferrybox shows: an `A` record from the domain to the host's address.
2. In the app's **Domains** tab, choose **Add domain**.
3. ferrybox checks the DNS and ports 80 and 443. It asks Let's Encrypt for a certificate only when both are right, because Let's Encrypt allows few failed tries.

**Check again** looks once more after you changed the DNS.

## HTTPS or HTTP only

**HTTPS** gets a certificate, and Caddy renews it by itself. **HTTP only** uses port 80 and no certificate: only for a private network, or when a proxy in front does HTTPS.

## States

| State | What to do |
| --- | --- |
| **Works** | Nothing |
| **No DNS record** or **DNS points elsewhere** | Add or fix the record that is shown |
| **Certificate ends in N days** | Usually nothing: Caddy renews it. Look if it stays |
| **Renewal failed** | Read why. Most often port 80 does not reach the host |

## A password in front

The key button on a domain asks visitors for a password before they see the site. Setting it needs the dashboard password. Leave it empty to ask for none.
