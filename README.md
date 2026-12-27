# go-links

Open-source marketing primitive written in Go.

This is the Go version of [blood-links](https://github.com/coreyhaines31/blood-links). There is also a Rust version, [`rust-links`](https://github.com/coreyhaines31/rust-links).

go-links is a short-link and UTM redirector in one small binary. You create a short link such as `/bf` that points at a destination URL. Each visit to `/bf` redirects to the destination and records the time, the referrer, and the destination's UTM parameters. You can then see clicks per link and per `utm_campaign`.

Everything stays on your machine in two plain text files. There are no accounts, no hosted service, no third-party analytics, and no tracking pixels. The server makes no outbound network calls.

## Build

You need Go 1.24 or newer. go-links uses only the Go standard library, so there are no third-party dependencies to fetch.

```sh
git clone https://github.com/coreyhaines31/go-links && cd go-links
go test ./...                       # runs the test suite
go build -o ./go-links ./cmd/go-links
```

Or install the binary into `$(go env GOPATH)/bin`:

```sh
go install github.com/coreyhaines31/go-links/cmd/go-links@latest
```

## Run

```sh
export LINKS_TOKEN="$(openssl rand -hex 24)"   # required, at least 16 characters
./go-links
# go-links: serving http://127.0.0.1:8080 with data in data
```

| Variable | Default | Meaning |
|---|---|---|
| `LINKS_TOKEN` | none (required) | Bearer token for the `/api` routes. The server won't start without one. |
| `LINKS_DATA_DIR` | `data` | Folder for `links.tsv` and `clicks.tsv`. Created when the first link is made. |
| `LINKS_PORT` | `8080` | Port to listen on, from 1 to 65535. |
| `LINKS_HOST` | `127.0.0.1` | `127.0.0.1` for this machine only, or `0.0.0.0` for every interface. |

The server speaks plain HTTP. To serve it on your own domain, put it behind a reverse proxy that terminates TLS, such as Caddy or nginx, and forward the `Referer` header. Ctrl-C or `SIGTERM` stops it after open requests finish.

| Exit code | Meaning |
|---|---|
| `0` | Stopped cleanly after Ctrl-C or `SIGTERM`. |
| `1` | The server failed, for example because the port is already in use. |
| `2` | A setting is missing or wrong. The message on stderr names it. |

## Use

Create a link. The destination carries the UTM parameters, so every click on the short link is credited to that campaign.

```sh
curl -H "Authorization: Bearer $LINKS_TOKEN" \
  -d '{"slug":"bf","url":"https://shop.example/?utm_source=newsletter&utm_medium=email&utm_campaign=black-friday"}' \
  http://127.0.0.1:8080/api/links
# {"slug":"bf","url":"https://shop.example/?utm_source=newsletter&utm_medium=email&utm_campaign=black-friday","created_at":"2026-11-27T09:00:00Z"}
```

Share `https://your.domain/bf`. A visit gets `302 Found` with `Cache-Control: no-store`, so browsers come back through the short link and each visit is counted.

See the numbers:

```sh
curl -H "Authorization: Bearer $LINKS_TOKEN" http://127.0.0.1:8080/api/reports/campaigns
# {"campaigns":[{"utm_campaign":"black-friday","clicks":3},{"utm_campaign":"(none)","clicks":1}]}

curl -H "Authorization: Bearer $LINKS_TOKEN" http://127.0.0.1:8080/api/reports/links
# {"links":[{"slug":"bf","url":"https://shop.example/?utm_...","clicks":2}, ...]}
```

Add `from` and `to` to count only the clicks between two UTC dates, both days included. Either one can be left out.

```sh
curl -H "Authorization: Bearer $LINKS_TOKEN" \
  "http://127.0.0.1:8080/api/reports/campaigns?from=2026-11-27&to=2026-11-30"
```

Point a link somewhere else, or delete it:

```sh
curl -X PUT -H "Authorization: Bearer $LINKS_TOKEN" \
  -d '{"url":"https://shop.example/?utm_source=newsletter&utm_medium=email&utm_campaign=cyber-monday"}' \
  http://127.0.0.1:8080/api/links/bf

curl -X DELETE -H "Authorization: Bearer $LINKS_TOKEN" http://127.0.0.1:8080/api/links/bf
```

### Routes

| Route | Auth | What it does |
|---|---|---|
| `GET /{slug}` | no | Redirects to the destination and records a click. `404` for an unknown slug. |
| `GET /healthz` | no | Answers `ok`. |
| `POST /api/links` | yes | Body `{"slug": "...", "url": "..."}`. `201` with the link, `400` for a bad slug, URL, or body, `409` when the slug is taken. |
| `GET /api/links` | yes | Lists every link. |
| `PUT /api/links/{slug}` | yes | Body `{"url": "..."}`. Changes the destination and keeps the slug and `created_at`. `200` with the link, `400` for a bad URL, `404` for an unknown slug. |
| `DELETE /api/links/{slug}` | yes | Deletes the link, so `/{slug}` answers `404`. `204`, or `404` for an unknown slug. |
| `GET /api/reports/links` | yes | Clicks per short link, most clicked first, including links with no clicks. Optional `?from=YYYY-MM-DD&to=YYYY-MM-DD`. |
| `GET /api/reports/campaigns` | yes | Clicks per `utm_campaign`, most clicked first. Clicks without one are under `(none)`. Optional `?from=YYYY-MM-DD&to=YYYY-MM-DD`. |

API errors are JSON such as `{"error":"slug is already taken"}`. A request without the right `Authorization: Bearer <token>` header gets `401` with `WWW-Authenticate: Bearer`. A `from` or `to` that isn't a real `YYYY-MM-DD` date, or a `from` after `to`, is a `400`. A request body over 64 KiB is a `413`. A known path with the wrong method is a `405` with an `Allow` header, and `HEAD` is answered like `GET`.

A slug is 1 to 64 letters, digits, `-` or `_`; `api` and `healthz` are reserved. A destination is an absolute `http://` or `https://` URL of printable ASCII, up to 2,048 bytes (percent-encode anything else).

## Data

Both files are tab-separated, one record per line, so you can read them with `cut`, `awk`, a spreadsheet, or DuckDB. `clicks.tsv` is only ever appended to. `links.tsv` gets a line appended for each new link and is rewritten in one atomic replace when a link is edited or deleted.

- `links.tsv`: `slug`, `url`, `created_at`
- `clicks.tsv`: `at`, `slug`, `referrer`, `utm_source`, `utm_medium`, `utm_campaign`, `utm_content`, `utm_term`

Times are RFC 3339 in UTC, to the second. A click stores the UTM parameters of the destination at the moment of the click, so editing a link doesn't move its earlier clicks to the new campaign. Deleting a link keeps its clicks: they still count in the campaign report, and they count toward a new link that later reuses the slug. Referrers are cut to 1,024 bytes, and tabs or line breaks in any value become spaces. A click records no IP address, user agent, or cookie.

A click that can't be written still redirects, and the server logs the failure to stderr.

## Layout

- `cmd/go-links`: the command, which reads settings from the environment and runs the server.
- `internal/links`: UTM parsing, the TSV store, the reports, and the HTTP handler.

The tests use temporary folders and HTTP servers on `127.0.0.1:0`, never the public internet. CI runs `go test -race ./...`, `go vet ./...`, and `go build ./...` on Go 1.24 and the latest Go.

## Not in v1

Counting unique visitors and serving TLS directly are out of scope for now. Each request reads the link file from disk, which is fine for hundreds of links and a modest click rate. One process owns the data folder: running two servers on the same folder can let them create the same slug twice.

## License

MIT. See [LICENSE](LICENSE).

## Related

This redirector records clicks and campaign parameters. For fuller marketing attribution, see [Headstream](https://headstream.app).

## Other Go primitives

Other small open-source tools in the same set of Go primitives:

- [go-analytics](https://github.com/coreyhaines31/go-analytics): a small self-hosted collector for pageviews and custom events
- [go-seo-crawler](https://github.com/coreyhaines31/go-seo-crawler): crawls a site and reports SEO problems
- [go-forms](https://github.com/coreyhaines31/go-forms): a single-binary endpoint that stores HTML form submissions
- [go-email-verifier](https://github.com/coreyhaines31/go-email-verifier): checks whether an email address can receive mail
- [go-sitemap](https://github.com/coreyhaines31/go-sitemap): checks sitemaps and robots.txt, and generates sitemaps
- [go-structured-data](https://github.com/coreyhaines31/go-structured-data): checks a page's JSON-LD structured data
- [go-og-image](https://github.com/coreyhaines31/go-og-image): writes 1200x630 Open Graph PNG images
- [go-link-preview](https://github.com/coreyhaines31/go-link-preview): reads a page's title, description, and Open Graph and Twitter tags
- [go-uptime](https://github.com/coreyhaines31/go-uptime): checks a site's status, response time, and TLS certificate expiry
- [go-webhooks](https://github.com/coreyhaines31/go-webhooks): stores incoming webhooks and forwards them with retries
- [go-invoice](https://github.com/coreyhaines31/go-invoice): renders an invoice PDF from JSON
- [go-email-auth](https://github.com/coreyhaines31/go-email-auth): checks a domain's SPF, DMARC, and DKIM records
- [go-llms-txt](https://github.com/coreyhaines31/go-llms-txt): checks that a site's llms.txt exists and has the usual shape
