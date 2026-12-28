# Brand marks: sources (Apps mockup, T-109)

Rendered only by `BrandIcon` (`src/components/brand-icon.tsx`). Used only to name a product (a git host, a runtime, a DNS provider); never recoloured except to `currentColor`, never stretched, combined or animated.

| Brand | File | Source | Licence / rules |
| --- | --- | --- | --- |
| Amazon Route 53 | `route53.ts` (path data, 80×80: purple gradient tile, white shield; rows show the shield alone in currentColor) | AWS Architecture Icons, `Arch_Amazon-Route-53_64.svg` (https://aws.amazon.com/architecture/icons/), 2026-12-28 | AWS allows these icons in architecture diagrams and materials such as docs and presentations; other use needs a licence (https://aws.amazon.com/trademark-guidelines/); don't modify the icon |
| GitHub, Git, GitLab, Docker, Cloudflare, Let's Encrypt, Caddy, PostgreSQL, MySQL, MariaDB, Redis, n8n, Uptime Kuma, Node.js, Bun, npm, PM2, Go, Python, NGINX | `simple.ts` (path data, 24×24) | Simple Icons 16.40.0, https://simpleicons.org, copied as data (no package added) | CC0-1.0 for the files; each mark stays under its owner's trademark rules (Simple Icons DISCLAIMER.md) |

Before part 7: either add the `simple-icons` package (CC0, tree-shaken single imports; a new dependency, so it needs the owner's yes) or keep these copied paths.
