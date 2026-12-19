# Eranos

Share costs with housemates or friends, and always know who owes whom.

In ancient Athens, an *eranos* (ἔρανος) was a meal where everyone paid their share, and also a loan that friends pooled for one of them, paid back over time.

## The problem

In a shared house, the rent, electricity, Wi-Fi and groceries get paid by whoever is home with a card. Who paid what lives in a WhatsApp group and in people's heads. Nobody is quite sure what they owe, and settling up means someone sitting down with a spreadsheet.

Eranos keeps one shared tab per house or trip. Anyone in it adds what they paid, everyone sees their balance, and Eranos works out a short list of payments that squares everyone up.

## What works now

- **A web app for phones.** Start a group, send its link, and everyone sees what they owe. Adding an expense takes the amount, what it was for, and Save.
- **Groups shared by a link.** No accounts: the group's ID is a 128-bit random secret, so the link is the key. Post it in the house chat.
- **Three ways to split.** Equally (the default), by shares (rent by room size, say 2:1:1), or by exact amounts.
- **Balances and settling up.** Everyone's balance, and suggested payments that bring them all to zero.
- **Payments.** Record "Ali paid Mei RM585.80" and the balances follow.
- **Fixing a mistake.** Tap an expense to change or delete it, or a payment to delete it. If someone else changed that expense while you had it open, your change is refused rather than saved over theirs, and the app shows you theirs.
- **On the home screen.** The app can be added to a phone's home screen. Added from a group's page, it opens that group.
- **Live.** While a group's page is open, what the others add, change or delete shows on it without reloading. If the connection drops, the page says so, and catches up once it's back. With Redis, this works across several servers.
- **Safe retries.** Send an `Idempotency-Key` header and the same request is saved once, however many times it arrives.
- **Kept in MySQL, or in memory.** Give it a MySQL database and the tab is kept there. Without one, everything is kept in memory and is gone when the server stops.
- **No accounts.** The first time a link is opened on a phone, the app asks who you are, and the phone remembers.

## Run it

You need Go 1.27 or later (`winget install GoLang.Go`) for the server, and Node 22 or later (`winget install OpenJS.NodeJS.LTS`) for the web app.

```powershell
go run ./cmd/eranos    # the API, at http://127.0.0.1:8080
go test ./...          # the server's tests
```

While the server runs, Vite serves the web app and passes `/api` on to it, WebSockets included:

```powershell
cd web
npm install
npm run dev            # the app, at http://127.0.0.1:5173
npm test               # the app's tests
```

For the real thing, build the app and let the server serve it, from the same address as the API:

```powershell
cd web; npm run build; cd ..   # writes web/dist
$env:ERANOS_WEB_DIR = "web/dist"
go run ./cmd/eranos            # the app and the API, at http://127.0.0.1:8080
```

That keeps everything in memory. To keep it in MySQL 8.0 or later instead, name a database in `ERANOS_MYSQL_DSN`. The database must exist (`CREATE DATABASE eranos`), but the server creates its tables, and updates them when a new version needs it.

```powershell
$env:ERANOS_MYSQL_DSN = "eranos:secret@tcp(127.0.0.1:3306)/eranos"
go run ./cmd/eranos
```

The store's tests also run against MySQL 8.0 or later, when `ERANOS_TEST_MYSQL_DSN` names a database kept for testing. They leave their data in it.

```powershell
$env:ERANOS_TEST_MYSQL_DSN = "root:secret@tcp(127.0.0.1:3306)/eranos_test"
go test ./internal/store/
```

Live updates work without anything else when there's one server. To run several behind one address, give them all the same Redis in `ERANOS_REDIS_URL`, and each passes on its changes to the others' browsers. The tests that need Redis run when `ERANOS_TEST_REDIS_URL` names one. They use a channel of their own, and leave nothing behind.

```powershell
$env:ERANOS_REDIS_URL = "redis://127.0.0.1:6379/0"
go run ./cmd/eranos
$env:ERANOS_TEST_REDIS_URL = "redis://127.0.0.1:6379/0"
go test ./internal/live/
```

### With Docker

Docker Compose runs the server, the web app, MySQL 8.4 and Redis 8.12 together, with no Go, Node, MySQL or Redis to install:

```powershell
docker compose up --build    # the app at http://127.0.0.1:8080, its data kept in MySQL
docker compose down          # stop, keeping the data
docker compose down -v       # stop, and delete the data
```

They listen only on this computer: MySQL is at 127.0.0.1:3306, and Redis at 127.0.0.1:6379. MySQL's password is `eranos`, for local use: set `ERANOS_DB_PASSWORD` (in a `.env` file, say) before the first start to choose another. MySQL also has a database for the store's tests, and Redis serves the live updates' tests:

```powershell
$env:ERANOS_TEST_MYSQL_DSN = "eranos:eranos@tcp(127.0.0.1:3306)/eranos_test"
$env:ERANOS_TEST_REDIS_URL = "redis://127.0.0.1:6379/0"
go test ./...
```

## Try it

In PowerShell, with the server running:

```powershell
$api = "http://127.0.0.1:8080/api"

# A house of three.
$g = Invoke-RestMethod -Method Post "$api/groups" -ContentType "application/json" `
  -Body (@{ name = "Sri Petaling house"; members = @("Jay", "Ali", "Mei") } | ConvertTo-Json)
$jay, $ali, $mei = $g.members.id

# Jay paid the electricity: split equally, RM60.80 each.
Invoke-RestMethod -Method Post "$api/groups/$($g.id)/expenses" -ContentType "application/json" `
  -Headers @{ "Idempotency-Key" = [guid]::NewGuid().ToString() } `
  -Body (@{ description = "Electricity, November"; amount = "182.40"; paidBy = $jay } | ConvertTo-Json)

# Mei paid the rent: Jay has the big room, so it's split 2:1:1.
$rent = @{
  description = "Rent, December"; amount = "2100"; paidBy = $mei
  split = @{ type = "shares"; shares = @(
    @{ member = $jay; units = 2 }, @{ member = $ali; units = 1 }, @{ member = $mei; units = 1 }) }
} | ConvertTo-Json -Depth 5
Invoke-RestMethod -Method Post "$api/groups/$($g.id)/expenses" -ContentType "application/json" `
  -Headers @{ "Idempotency-Key" = [guid]::NewGuid().ToString() } -Body $rent

# Who owes whom, and how to settle it.
Invoke-RestMethod "$api/groups/$($g.id)/balances" | ConvertTo-Json -Depth 5

# The electricity was RM190: change it, naming the version you read.
$e = (Invoke-RestMethod "$api/groups/$($g.id)/expenses")[0]
Invoke-RestMethod -Method Put "$api/groups/$($g.id)/expenses/$($e.id)" -ContentType "application/json" `
  -Headers @{ "If-Match" = "`"$($e.version)`"" } `
  -Body (@{ description = $e.description; amount = "190"; paidBy = $e.paidBy; spentOn = $e.spentOn } | ConvertTo-Json)
```

## API

All requests and answers are JSON. Amounts are strings with up to two decimals (`"182.40"`). Dates are `YYYY-MM-DD` and default to today in Malaysia.

| Request | What it does |
| --- | --- |
| `POST /api/groups` | Makes a group: `{"name", "members": ["Jay", ...]}` |
| `GET /api/groups/{group}` | The group and its members |
| `POST /api/groups/{group}/members` | Adds someone: `{"name"}` |
| `POST /api/groups/{group}/expenses` | Adds an expense: `{"description", "amount", "paidBy", "spentOn", "split"}` |
| `GET /api/groups/{group}/expenses` | Every expense, oldest first |
| `PUT /api/groups/{group}/expenses/{expense}` | Changes an expense: the same body as adding one, with `If-Match` |
| `DELETE /api/groups/{group}/expenses/{expense}` | Deletes an expense, with `If-Match` |
| `POST /api/groups/{group}/payments` | Records a payment: `{"from", "to", "amount", "paidOn"}` |
| `GET /api/groups/{group}/payments` | Every payment, oldest first |
| `DELETE /api/groups/{group}/payments/{payment}` | Deletes a payment |
| `GET /api/groups/{group}/balances` | Everyone's balance, and the payments that would settle up |
| `GET /api/groups/{group}/live` | A WebSocket that says each time the group changes |
| `GET /healthz` | `ok` while the server is up |

An expense's `split` is optional; without one it's shared equally by everyone. Otherwise it's one of:

- `{"type": "equal", "members": [ids]}`: equally between some of the group;
- `{"type": "shares", "shares": [{"member", "units"}]}`: in proportion to units, from 1 to 1000 each;
- `{"type": "exact", "amounts": [{"member", "amount"}]}`: given amounts, which must add up to the total.

An expense has a `version`: 1 when it's added, and one more with each change. To change or delete it, send the version you read in an `If-Match` header, as its ETag: `If-Match: "1"`. If someone has changed it since, the answer is 412 and nothing is saved. A change answers with the expense and its new `ETag`, and sent again after it went through, it gets the same answer rather than a 412. A delete answers 204, with no body. Deleted expenses and payments drop out of the lists and the balances. A payment is never changed, so deleting one needs no version: if it was wrong, delete it and record the right one.

The live WebSocket sends `{"type": "changed"}` each time something in the group is saved, and nothing else: to see what changed, read the group again. Read it again each time the connection opens, too, for anything missed while it was closed. Several changes close together may come as one message. The server pings every 30 seconds, and when it stops, it closes the connection with 1001 (going away): connect again, to another server if there is one. From a browser, it accepts a connection only for a page of its own, as the `Origin` header says.

With the web app, the server also serves its pages: `/`, and `/g/{group}`, the address a group's link points to. Each group's page has a web app manifest of its own, at `/g/{group}/manifest.webmanifest`.

Errors come back as `{"error": "..."}` in plain words. The status is 400 for a mistake in the request, 404 for an unknown group, expense or payment, 409 for a name already in the group, 412 for a change to an expense that someone has changed since, 422 for an `Idempotency-Key` reused with a different request, 428 for a change without `If-Match`, and 503 when no more browsers can watch the group live (100 on each server), or while the server is stopping. A retried request that was already saved gets `200` and the original record, instead of `201`.

## Decisions

- **Money is whole sen, in an `int64`.** A float can't hold 0.10 exactly, and the errors add up. Amounts travel as strings, so no client reads them into a float either.
- **Every split adds up to the total, to the sen.** Each part is rounded down, and the sen left over go to the parts rounded down the most, with ties going to whoever is listed first. RM10 between three is 3.34, 3.33 and 3.33, every time.
- **Settling up: exact matches first, then largest to largest.** Anyone who owes exactly what someone is owed pays them directly. Then whoever owes the most pays whoever is owed the most, until everyone is at zero. Each payment clears at least one person, so it takes at most one payment fewer than the number of people. Finding the true minimum is NP-hard, and this is close enough for a household.
- **Idempotency keys, as in payment APIs.** The client sends a fresh key with each new expense or payment. If the same key arrives again with the same request, the first answer is returned and nothing new is saved. If it arrives with a different request, that's refused with 422, following the IETF's Idempotency-Key draft.
- **A change names the version it was made to.** Two housemates fixing the same expense at once shouldn't undo each other's fixes unseen. So each change or delete names, in `If-Match`, the version it was made to, and the second of two is refused with 412. The app then shows that person the expense as it is now. In MySQL, a change locks the expense's row, so of twenty changes sent at once exactly one wins. Resending a change is safe: if it already went through, the expense already says what the change asks, and the answer is 200.
- **Deleting keeps the row.** A deleted expense or payment is marked, not removed. It drops out of every list and balance, but its Idempotency-Key stays used. So a phone that resends the request that added it, late, gets back what was saved, and doesn't add it again.
- **A group's page installs as that group.** Each group's page names a web app manifest that starts at that page. An iPhone keeps a home screen app's storage apart from Safari's, so an app that always opened on the home page wouldn't know any groups there. On Android the storage is shared, so either works.
- **The link is the key.** It's simple enough for a group of housemates, but the group ID is a secret. So logs record the route pattern (`/api/groups/{group}`), never the path.
- **The database settles races, not the server.** In MySQL, unique indexes keep names and Idempotency-Keys unique, and adding someone locks the group's row so that the 50-person cap holds. If two copies of a request race, the index saves one, and the other reads back what was saved. Nothing depends on a lock inside one server, so several servers can share the database.
- **Stopping lets requests finish.** On Ctrl+C, or when Docker stops it, the server takes no new requests and gives those in progress up to 5 seconds. If it has to cut any off, it logs a warning. Each write is one MySQL transaction, so it's saved whole or not at all, and resending it with its Idempotency-Key is safe. Compose waits 10 seconds before killing it, since Docker Desktop would otherwise kill it after 3.
- **The app and the API share one server.** So there's one address and no CORS. Every page is sent with a Content-Security-Policy that lets it load and talk to nothing but that server, and with `Referrer-Policy: no-referrer`, so the browser never passes a group's secret link on to another site. The policy's `'self'` should take in a WebSocket to the same server, but Safari hasn't always agreed, so the policy also names the server's own host for WebSockets.
- **Live news is only a hint.** The WebSocket says only that a group changed, and the page reads the group again over the API: on each message, and each time it connects. So a lost message, or a dropped connection, can't leave a page wrong for long, only late. A server starts watching for a browser before the connection opens, so nothing saved once it's open is missed. The cost: the phone that made a change reads the group twice, once after saving and once on the news.
- **Redis carries the news between servers.** Each server publishes "this group changed" on one channel, and passes on to its own browsers the news for the groups they watch. Redis pub/sub keeps nothing, so news sent while a server's connection to Redis is down is lost: when it reconnects, it tells every browser it has to read again.
- **Saving never waits for the news.** News goes out in the background, with 10 seconds to get there, so a save takes as long with Redis down as up. A group has news on its way at most once at a time: changes saved meanwhile go out after it, together. So while Redis is down, the news can't pile up. In a test with Redis stopped, a save took 0.25 seconds where it had taken 2.6 when it waited.
- **A slow browser can't hold the others up.** Each browser watching has room for one piece of news. News that comes while it's full is folded into it, since "the group changed" twice means the same as once.
- **Stopping sends browsers away.** The server closes live connections with "going away", and they reconnect, to another server if there is one. It also waits for the last news to go out. A live connection outlasts the server's read and write timeouts, so those are cleared for it.
- **Money stays exact in the browser too.** The app keeps amounts as sen in a `bigint`, reads them by the server's rules, and is tested against the server's own cases.
- **Saving is safe to repeat.** Each form keeps one Idempotency-Key while its request stays the same, so a double tap, or a resend after an answer that never came, saves once. Change the request and it gets a new key, since the server refuses a key reused for another one.
- **One set of tests for every store.** Any store must pass the same tests (`internal/store/storetest`), from names that differ only in case to fifty retries of one request arriving at once, and twenty changes to one expense. So a store that keeps the data in a database can't quietly behave differently from the one in memory.
- **Plain Go, no framework.** The standard library's router handles methods and path parameters. The domain (`internal/ledger`, `internal/money`) knows nothing about HTTP or storage, so it's tested on its own, including 2,000 randomly generated tabs.

## Layout

```
cmd/eranos/         The server
internal/money/     Amounts in sen: parsing, formatting, JSON
internal/ledger/    Splitting, balances and settling up
internal/store/     Groups, members, expenses and payments: in memory, or in MySQL
  migrations/       The MySQL tables, one change per file
  storetest/        The tests every store must pass
internal/api/       The HTTP API, and its WebSocket
internal/live/      Live updates: who watches which group, and news between servers over Redis
internal/web/       Serves the web app's built files
web/                The web app: React and TypeScript, built with Vite
Dockerfile          The image: the app built with Node, and a static binary on distroless
compose.yaml        The server, MySQL and Redis together, for Docker Compose
docker/             MySQL's first-start script, which adds the test database
```

## Plan

1. Core ledger and REST API, in memory. **Done.**
2. MySQL storage, with migrations, and Docker Compose to run it all with one command. **Done.**
3. A phone-first web app: open the link, see your balance, add an expense in a few taps, fix a mistake, and keep it on the home screen. **Done**, in React and TypeScript.
4. Live updates over WebSockets, so an expense added on one phone shows on the others, with Redis pub/sub to pass the news between servers. **Done.**
5. Reminders: a queue (RabbitMQ) and a worker that nudges anyone who has owed money for a week.
6. GitHub Actions for tests and builds, Prometheus metrics with a Grafana dashboard, and a load test.
7. Deploy.
