---
title: Domains
description: A domain for an app, its DNS record and its HTTPS certificate.
---

Each web service can have any number of domains. [Domains](dashboard:/apps/domains) lists every app's domains, trouble first. An app's own are under its **Domains** tab.

## Add a domain

1. In the app's **Domains** tab, choose **Add domain**. ferrybox shows the record it needs: an `A` record from the domain to the host's address.
2. Add that record at your DNS provider, or choose **Add the record for me** when your [DNS is connected](#dns-records).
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

## DNS records

ferrybox can show and change the records of your domains at Cloudflare and Route 53. This is new, so read each question before you say yes: a wrong record takes a site or its mail down.

On [Domains](dashboard:/apps/domains), choose **Connect DNS**:

- **Cloudflare**: an API token. At Cloudflare, open **My Profile**, **API Tokens**, **Create Custom Token**. Give it the permissions **Zone, Zone, Read** and **Zone, DNS, Edit**, and only the zones ferrybox may change. Adding it needs your dashboard password. The token stays in the secret store of this computer.
- **Route 53**: one of your [AWS profiles](../aws/sign-in.md). It has to be allowed `route53:ListHostedZones`, `route53:ListResourceRecordSets` and `route53:ChangeResourceRecordSets`. ferrybox uses the `aws` command, and keeps no key.

A zone's page lists its records, with **Add record**, and change and delete on each line.

### How a change goes

1. ferrybox reads what is there and shows old and new. Nothing changes until you say yes.
2. `MX`, `TXT` and `NS` records ask a second time: mail and whole subdomains hang on them.
3. If the record changed since you looked, ferrybox writes nothing. A new record is never written over one that is there.
4. ferrybox sends the change once, and then looks whether it is there.

Under **Changes by ferrybox**, **Undo** puts back what was there. It asks in the same way, and is refused when someone changed the record since.

**Not known** means that the provider did not answer, and the change is not there yet. It can still arrive, so ferrybox changes nothing of that name until you choose **Look again** and it knows.

### What it only shows

- The zone's own `NS` and `SOA` records. ferrybox never changes them.
- Types other than `A`, `AAAA`, `CNAME`, `TXT`, `MX` and `NS`.
- At Route 53: aliases, and weighted, latency, failover and other routed records.
- At Cloudflare: a record whose values have different TTLs or proxy settings, or a setting ferrybox does not know.

The line says why. Change these at the provider.

## A password in front

The key button on a domain asks visitors for a password before they see the site. Setting it needs the dashboard password. Leave it empty to ask for none.
