# Anti-Counterfeit Verification App

A public page where buyers check the code on a product, and a workplace for the brand that creates the
codes, sees which ones were copied, and follows up reports.

**A copied code gets the same answer as the genuine one.** The application sees codes, not products. Whoever
copies a label with its code gets a good answer for the first copies, too. A copied code can only be detected
by suspicious repeat scans: more visitors, more countries or later dates than one product explains. Use it
together with a label that is hard to copy, and with features a buyer can compare.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and an automated
run through its pages, forms and API with test data. It has not been used in production, has had no independent
security review, and has not been tested behind a real reverse proxy or under heavy public traffic.

## Features

- **Codes nobody can guess:** 15 random characters from the operating system and a check character that
  finds typing errors. Codes come in a file with the address for a QR code, once.
- **Only hashes are stored.** Neither an administrator nor a stolen backup can reveal the codes.
- **Import** of codes that are already printed. Short codes and running numbers are refused.
- **A page for buyers** without an account. It says what is known, how often the code was checked before, and
  what to compare on the product. It never says that the product in the hand is genuine.
- **Limits** for each visitor: checks an hour, and a lower number of unknown codes an hour.
- **Signs of copies** open a case: many different visitors, a new visitor long after the first check, several
  countries, a country where the product is not sold, or a check before the batch was released.
- **Reports of buyers** with shop, city and description become cases. Cases with the same shop or the same code
  are shown together, and are closed with a result.
- **Block** a single code or a stolen roll of labels, and **recall** a batch with a notice for its buyers.
- **Statistics** by product, batch, country or month, a list of all checks, and CSV exports.
- **Storage time:** checks, visitor marks and contact data of closed reports are deleted after the days you set.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8124. On the first start, the console prints a setup code for creating the
administrator. Buyers use `/` and `/check`, staff sign in at `/login`.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8124` | Address to listen on. Use `0.0.0.0:8124` to reach it from other computers |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |
| `TRUST_PROXY` | empty | Set to `true` only behind one reverse proxy that adds the visitor to `X-Forwarded-For` |

Behind a proxy without `TRUST_PROXY`, all buyers count as one visitor. With `TRUST_PROXY` but without a proxy,
anybody can invent an address and get around the limits.

## Set up

1. Under "Limits and texts", enter the public address. It is printed on labels, so choose one that you will keep.
2. Add a product, the countries where it is sold, and what a buyer can compare. This text is public.
3. Add a batch, create its codes, and give the file to the printer over a safe channel. Delete it afterwards.
4. Release the batch when the goods leave. Until then every check of its codes opens a case.
5. Look at the open cases every day, and close them with what you found.

Put the code under a scratch layer or inside the pack if you can. A code that can be read on the shelf can
be copied on the shelf.

## Rules and formulas

- A code has 15 random characters out of 31, about 74 bits. Even with ten million codes in use, a guess hits
  one in about 2 × 10¹⁵ attempts. The check character is Σ position × value modulo 31.
- A visitor is a network address, for IPv6 its /64 network. A check stores a keyed mark of address and code
  instead of the address. It is different for each code. Treat it as personal data all the same.
- Suspicious = different visitors since the first check or the last harmless case > your limit, or a new
  visitor more than the set days later, or two countries given for one code.
- While such a case is open, every buyer of this code is warned. "Harmless" starts the counting again.
- Order of the answers: blocked, recalled, not released, suspicious, checked before, first check, unknown.
- Opening the address of a QR code only fills in the form. The check counts when the buyer presses "Check",
  because chat programs and mail filters open addresses on their own.
- Checks of signed-in staff are answered but not counted.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Cases | `/cases` | Viewer |
| Checks | `/checks` | Viewer |
| Look up a code | `/unit` | Viewer |
| Batches and codes | `/batches` | Viewer |
| Products | `/products` | Viewer |
| Statistics | `/stats` | Viewer |
| Page for buyers | `/check` | Viewer |
| Limits and texts | `/settings` | Product manager |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything except the contact data of buyers in cases |
| Brand protection | Also see contact data, close cases, and block codes and number ranges |
| Product manager | Also manage products, batches, limits and texts, create and import codes, release and recall |
| Administrator | Also manage users, API tokens, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". Another website of the brand can ask for its own visitors
with a brand protection token. Keep the token on the server, never in a page or a phone app.

    curl -X POST http://127.0.0.1:8124/api/v1/checks -H "Authorization: Bearer TOKEN" \
      -d '{"code":"QX7M-2KP9-4T","visitor":"203.0.113.7","country":"Spain"}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8124/api/v1/cases?state=closed"
    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8124/api/v1/batches

    curl -X POST http://127.0.0.1:8124/api/v1/batches/1/release -H "Authorization: Bearer TOKEN"

`visitor` is required, because the limits count by it. `country` must be one of the countries of your products
or `Another country`; other values are ignored. `result` is `first`, `again`, `repeat`, `suspicious`, `early`,
`blocked`, `recalled` or `unknown`. Show `headline` and `advice` to the buyer rather than "genuine". Too many
attempts answer 429 with `Retry-After`, a refused request answers 422 with an `error` text. The release needs a
product manager token.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/checks` | Brand protection |
| GET | `/api/v1/cases` | Viewer |
| GET | `/api/v1/batches` | Viewer |
| POST | `/api/v1/batches/{id}/release` | Product manager |
<!-- /endpoints -->

## Limits

- It cannot tell a genuine product from a copy with the same code, and the first buyer of a copy is not warned.
- Visitors are counted by network address. People behind one connection count as one, and one person on two
  networks counts as two. The country is what the buyer chooses, not a measured place.
- The limits stop trying out codes, not an attack that floods the server. Put a proxy with protection in front.
  The counters are in memory and start again with the application.
- QR images and labels are not made. The file has the addresses, and the printer or a label program makes the codes.
- No SMS or phone app, and the pages are in English only.
- At most 100,000 codes at a time and 1,000,000 in a batch. All hashes are held in memory. Lists show at most
  2,000 checks for one code and 2,000 unknown codes an hour; further ones are only counted or dropped.
- Privacy law may require more than the default text: have it checked for the countries you sell in.
- One server process per data folder. The database is held in memory, which suits one site.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
