# Brand marks: sources (Apps mockup, T-109)

Rendered only by `BrandIcon` (`src/components/brand-icon.tsx`). Used only to name a product (a git host, a runtime, a DNS provider); never recoloured except to `currentColor`, never stretched, combined or animated.

| Brand | File | Source | Licence / rules |
| --- | --- | --- | --- |
| GitHub, Git, GitLab, Docker, Cloudflare, Let's Encrypt, Caddy, PostgreSQL, MySQL, MariaDB, Redis, n8n, Uptime Kuma, Node.js, Bun, npm, PM2, Go, Python, NGINX | `simple.ts` (path data, 24×24) | Simple Icons 16.40.0, https://simpleicons.org, copied as data (no package added) | CC0-1.0 for the files; each mark stays under its owner's trademark rules (Simple Icons DISCLAIMER.md) |
| AWS (for Route 53) | `aws.ts` (path data, 109×64, mono) | Brandfetch, AWS brand `idVoqFQ-78`, `Amazon_Web_Services_Logo_2.svg` (squid-ink Smile logo) | AWS trademark guidelines (https://aws.amazon.com/trademark-guidelines/): the Smile logo is an AWS Mark; only "Powered by AWS" is licensed. Fine for a private mockup; decide before a release |

Before part 7: either add the `simple-icons` package (CC0, tree-shaken single imports; a new dependency, so it needs the owner's yes) or keep these copied paths.
