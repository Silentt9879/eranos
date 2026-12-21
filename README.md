# Eranos

[![CI](https://github.com/Silentt9879/eranos/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Silentt9879/eranos/actions/workflows/ci.yml)

*Share costs with housemates or friends, and always know who owes whom.*

In ancient Athens, an *eranos* (ἔρανος) was a meal where everyone paid their share, and also a loan that friends pooled for one of them, paid back over time. This Eranos is a shared tab for a house or a trip: anyone in it adds what they paid, everyone sees their balance, and it works out a short list of payments that squares everyone up.

In a shared house, the rent, electricity, Wi-Fi and groceries get paid by whoever is home with a card. Who paid what lives in a WhatsApp group and in people's heads, nobody is quite sure what they owe, and settling up means someone sitting down with a spreadsheet. Eranos keeps one tab per house, made for phones: open the link, see what you owe, and add an expense in a few taps.

**Live demo: [eranos.silentindustries.dev](https://eranos.silentindustries.dev)**. Tap **Try an example house** to look around as Jay, or start a group and open its link on a second phone, to see an expense reach it. It's on a free plan that sleeps when nobody is using it, so the first page can be slow to load, and it keeps everything in memory, so it forgets every group when it sleeps. Reminders, MySQL, Redis, RabbitMQ and the monitoring are in the [full setup](#running-it-locally), which runs with one command.

## Screenshots

| Starting a group | A group | Adding an expense | Paying back |
| --- | --- | --- | --- |
| <img src="docs/screenshots/home.png" width="170" alt="The home page, starting a group called Sri Petaling house with Jay, Ali and Mei"> | <img src="docs/screenshots/group.png" width="170" alt="A group's page as Jay: you owe RM1,000.24, pay Mei, what's still to settle between the others, and everyone's balance"> | <img src="docs/screenshots/add-expense.png" width="170" alt="Adding RM240 for an aircon service, split by shares: 2 for Jay, and 1 each for Ali and Mei"> | <img src="docs/screenshots/pay.png" width="170" alt="Recording that Jay paid Mei RM1,000.24"> |

## Features

- Start a group with its name and who's in it, and send its link to the others. There are no accounts: the group's ID is a 128-bit random secret, so the link is the key. The first time a link is opened on a phone, the app asks who you are, and remembers
- Just looking? **Try an example house**, on the home page, opens a house of three with a month of bills, as Jay: the house in the screenshots. It's a group like any other, so anything in it can be changed
- Add an expense in a few taps: the amount, what it was for, and **Save**. It's split equally unless you choose otherwise: by shares (rent by room size, say 2:1:1), or by exact amounts
- Your balance and everyone else's, with suggested payments that bring everyone to zero, and an **I've paid** button to record one
- Tap an expense to change or delete it, or a payment to delete it. If someone else changed that expense while you had it open, your change is refused rather than saved over theirs, and the app shows you theirs
- Live updates: while a group's page is open, what the others add, change or delete shows on it without reloading. If the connection drops, the page says so, and catches up once it's back. With Redis, this works across several servers
- Reminders as phone notifications: turn them on in a group, and if you've owed money there for a week, your phone gets "You owe Mei RM50.00". They come at most once a week, between 10 in the morning and 8 at night, Malaysian time. A worker sends them through a RabbitMQ queue and the browser's own push service. On an iPhone or iPad, they come only to the app added to the Home Screen
- The app can be added to a phone's home screen. Added from a group's page, it opens that group
- A JSON REST API, where a request sent again with the same `Idempotency-Key` is saved once, however many times it arrives
- The tab is kept in MySQL, or, with no database, in memory, until the server stops
- Metrics for Prometheus: requests by route, status and time, live connections, reminders, jobs on the queue, and MySQL's connections. Compose runs Prometheus to collect them, and Grafana with a dashboard of them
- A load test, for k6, in which each virtual user is a phone with a group's page open. On one desktop, 300 phones had 95% of their requests answered within 8 ms, and the limit was about 2,500 requests a second

## How the money works

The rules live in [`internal/money/money.go`](internal/money/money.go) and [`internal/ledger/ledger.go`](internal/ledger/ledger.go):

- Money is whole sen in an `int64`. A float can't hold 0.10 exactly, and the errors add up. Amounts travel as strings (`"182.40"`), so no client reads them into a float either. The app keeps them as sen in a `bigint`, and is tested against the server's own cases.
- Every split adds up to the total, to the sen. Each part is rounded down, and the sen left over go to the parts rounded down the most, with ties going to whoever is listed first. RM10 between three is 3.34, 3.33 and 3.33, every time.
- Settling up pays exact matches first. Anyone who owes exactly what someone is owed pays them directly. Then whoever owes the most pays whoever is owed the most, until everyone is at zero. Each payment clears at least one person, so it takes at most one payment fewer than the number of people. Finding the true minimum is NP-hard, and this is close enough for a household.
- The ledger knows nothing about HTTP or storage, so it's tested on its own, including 2,000 randomly generated tabs.

## How it stays right

- **Saving is safe to repeat.** The client sends a fresh `Idempotency-Key` with each new expense or payment, as with payment APIs. If the same key arrives again with the same request, the first answer is returned and nothing new is saved. If it arrives with a different request, that's refused with 422, following the IETF's Idempotency-Key draft. The app keeps one key per form while its request stays the same, so a double tap, or a resend after an answer that never came, saves once.
- **A change names the version it was made to.** Two housemates fixing the same expense at once shouldn't undo each other's fixes unseen. So each change or delete names, in `If-Match`, the version it was made to, and the second of two is refused with 412. The app then shows that person the expense as it is now. Resending a change is safe: if it already went through, the expense already says what the change asks, and the answer is 200.
- **Deleting keeps the row.** A deleted expense or payment is marked, not removed. It drops out of every list and balance, but its Idempotency-Key stays used. So a phone that resends the request that added it, late, gets back what was saved, and doesn't add it again.
- **The database settles races, not the server.** In MySQL, unique indexes keep names and Idempotency-Keys unique, adding someone locks the group's row so that the 50-person cap holds, and a change locks the expense's row, so of twenty changes sent at once exactly one wins. If two copies of a request race, the index saves one, and the other reads back what was saved. Nothing depends on a lock inside one server, so several servers can share the database.
- **One set of tests for every store.** Any store must pass the same tests ([`internal/store/storetest`](internal/store/storetest)), from names that differ only in case to fifty retries of one request arriving at once, and twenty changes to one expense. So the store that keeps the data in MySQL can't quietly behave differently from the one in memory.
- **Stopping lets requests finish.** On Ctrl+C, or when Docker stops it, the server takes no new requests and gives those in progress up to 5 seconds. If it has to cut any off, it logs a warning. Each write is one MySQL transaction, so it's saved whole or not at all, and resending it with its Idempotency-Key is safe. Compose waits 10 seconds before killing it, since Docker Desktop would otherwise kill it after 3.
- **CI tests against the real services.** On GitHub, the tests run with MySQL, Redis and RabbitMQ beside them, the versions Compose runs, rather than skipping what needs them. They run with the race detector there too, which needs a C compiler that a Windows PC often lacks. The actions are pinned to commit hashes, so a tag moved to other code can't change what runs.

## How it keeps a group private

- **The link is the key.** It's simple enough for a group of housemates, but the group's ID is a secret. So logs and metrics record the route pattern (`/api/groups/{group}`), never the path.
- **The app and the API share one server.** So there's one address and no CORS. Every page is sent with a Content-Security-Policy that lets it load and talk to nothing but that server, and with `Referrer-Policy: no-referrer`, so the browser never passes a group's link on to another site. The policy's `'self'` should take in a WebSocket to the same server, but Safari hasn't always agreed, so the policy also names the server's own host for WebSockets. Behind a proxy with a domain of its own, the server is asked for by its host's name, not the page's: `ERANOS_ORIGINS` names the page's, for the policy and for live updates.
- **Push services see nothing of the tab.** Each reminder is encrypted for the browser (RFC 8291, checked against the RFC's own example), and signed with the server's key (VAPID, RFC 8292), which the database keeps for every server and worker. The push service sees only a hash, to replace an older reminder still waiting.
- **Push goes only to push services.** Anyone with a group's link can name a browser's endpoint, so reminders go only to the push services of Chrome, Firefox, Edge and Safari, over https, following no redirects. A made-up endpoint can't aim the worker at anything else.

## How live updates work

The code is in [`internal/live`](internal/live) and [`web/src/live.ts`](web/src/live.ts):

- **The news is only a hint.** The WebSocket says only that a group changed, and the page reads the group again over the API: on each message, and each time it connects. So a lost message, or a dropped connection, can't leave a page wrong for long, only late. A server starts watching for a browser before the connection opens, so nothing saved once it's open is missed. The cost: the phone that made a change reads the group twice, once after saving and once on the news.
- **Redis carries the news between servers.** Each server publishes "this group changed" on one channel, and passes on to its own browsers the news for the groups they watch. Redis pub/sub keeps nothing, so news sent while a server's connection to Redis is down is lost: when it reconnects, it tells every browser to read again.
- **Saving never waits for the news.** News goes out in the background, with 10 seconds to get there, so a save takes as long with Redis down as up. A group has news on its way at most once at a time: changes saved meanwhile go out after it, together. So while Redis is down, the news can't pile up. In a test with Redis stopped, a save took 0.25 seconds where it had taken 2.6 when it waited.
- **A slow browser can't hold the others up.** Each browser watching has room for one piece of news. News that comes while it's full is folded into it, since "the group changed" twice means the same as once.
- **Stopping sends browsers away.** The server closes live connections with "going away", and they reconnect, to another server if there is one. It also waits for the last news to go out. A live connection outlasts the server's read and write timeouts, so those are cleared for it.

## How reminders work

The code is in [`internal/remind`](internal/remind), [`internal/queue`](internal/queue/queue.go), [`internal/push`](internal/push/push.go) and [`web/src/reminders.tsx`](web/src/reminders.tsx):

- **Reminders go through a queue.** Every minute, the worker works out who is due a reminder, and puts each on a queue in RabbitMQ, where it's kept on disk until it's sent. So a reminder survives the worker or RabbitMQ restarting. Each is handled at least once: one cut off as it was sent is sent again, and the phone shows the newer in place of the older.
- **Each reminder is claimed in the database, once.** Before queueing one, the worker marks the person reminded, only if nobody has since a week ago. Of several workers checking at once, one queues it. If it can't be queued, the mark is undone, and the person is due again at the next check.
- **Due means owing all week.** Someone is due when they've owed at least RM1.00 at every moment of the past week, going by the records as they are now, in the order they were added. A reminder that waited on the queue for more than an hour, or until after 8 at night, isn't sent: it goes back to be queued when it's time. Just before sending, the worker works out again what the person owes, so someone who has just paid isn't nagged, and the reminder says what they owe now.
- **Only who and when go through the queue.** A job names the group, the person and when they were claimed. What the reminder says is worked out as it's sent.
- **Failing push services get another try.** A reminder a push service couldn't take (429, a 5xx, or no answer) waits a minute in a retry queue, then is sent again, only to the browsers that didn't get it, up to 5 times. Then it goes to a failed queue, to be looked at. A browser its push service says has gone (404 or 410) is forgotten.
- **The worker reconnects to RabbitMQ itself.** When the connection drops, it dials again after 1, 2, 5, 10, then every 30 seconds, and the jobs it had taken go back on the queue. RabbitMQ's Go client has recovered on its own only since mid-2026 (v1.12), with fixes to it in every release since, while a loop of a few lines is easy to follow, and to test by cutting the connection.
- **The app turns reminders on per group.** One push subscription serves every group a browser reminds you in. The phone keeps which groups those are, tells the server again each time a group's page opens, as browsers renew subscriptions, and drops the subscription with its last group. Saying you're someone else turns your reminders off.
- **A group's page installs as that group.** Each group's page names a web app manifest that starts at that page. An iPhone keeps a home screen app's storage apart from Safari's, so an app that always opened on the home page wouldn't know any groups there. On Android the storage is shared, so either works.

## How it's monitored

The code is in [`internal/metrics`](internal/metrics/metrics.go), with each package's own metrics beside its code. Prometheus's settings are in [`docker/prometheus.yml`](docker/prometheus.yml), and Grafana's, with its dashboard, in [`docker/grafana`](docker/grafana):

![The top of the Grafana dashboard during a few minutes of made-up traffic: bursts of about 60 requests a second, no server errors, 95% answered within about 10 ms, the requests by route, and up to five browsers watching live](docs/screenshots/dashboard.png)

- **The metrics have an address of their own.** With `ERANOS_METRICS_ADDR` set, the server and the worker serve `/metrics` there, apart from the app, so putting the app online doesn't put its metrics online. Under Compose they're served on Compose's own network only, and Prometheus collects them every 15 seconds, with how many reminders wait on each RabbitMQ queue, and how many workers take from it.
- **No metric names a group or a person.** Requests are counted and timed by their route pattern, as the logs record them. So a group's ID never shows in the metrics, and the number of series stays the same however many groups there are. CI checks that the API's metrics hold neither the ID of the group it made nor that of anyone in it.
- **What's counted.** Requests by route and status, and how long they took. Browsers watching live, news passed on or lost, and the times every page was told to read again. MySQL's connections, and waits for one. Checks for who is due a reminder, reminders queued, and what push services said of each. Jobs by what became of them, how long they took, and whether the worker is taking jobs at all. With Go's own: memory, goroutines and garbage collection.
- **Counts start at 0.** A count of failures that only appeared with the first failure couldn't be graphed, or alerted on, before it. So every result is there from the start, at 0. Counts by route and status can't all be listed in advance, so Compose has Prometheus put a 0 where the Go client says each began. Without it, `rate()` would miss a route's first requests.
- **A WebSocket is counted, not timed.** It stays open as long as its page, so its time would swamp the requests'.
- **The dashboard is kept in the repo.** Grafana loads its data source and the dashboard from files as it starts, and they can't be changed in Grafana, so what's in the repo is what's shown. It opens on the dashboard, without signing in, for anyone on this computer: a row of headline numbers, then requests, live updates, reminders, MySQL and Go. CI runs every query on it through Grafana.
- **Colours keep their meaning.** Each outcome has its own colour on every chart, whatever else is shown: blue for what went through, yellow for what's tried again, red only for what failed. The colours were checked to stay apart for colour-blind readers, on Grafana's dark background.
- **Grafana doesn't call home.** Usage reports, checks for new versions, its news feed, avatars and plugin downloads are all turned off.

## How it holds up under load

The load test is [`loadtest/eranos.js`](loadtest/eranos.js), for [k6](https://grafana.com/docs/k6/). Each virtual user is a phone with a group's page open, doing what the app does. It reads the group, its expenses, its payments and the balances, and keeps the group's WebSocket open. Every few seconds it adds an expense, records a payment, changes one, or just looks. After its own save it reads the page again, and so does every phone on the group once the news reaches it. Three phones share each group, and after 30 to 90 seconds a phone closes the page and opens it again.

The test fails if more than 1% of requests fail, or a WebSocket drops. It also fails unless 95% of reads are answered within 200 ms, 95% of saves within 500 ms, and the news of 95% of changes reaches the phones within a second. It was run on one desktop, a 6-core Ryzen 5 5500, with everything in Docker Desktop's VM (12 logical processors, 8 GB), k6 included:

- **300 phones, each acting every 5 to 15 seconds** (the default): passed. During the 3 minutes at 300, the server answered about 170 requests a second. 95% of reads were answered within 6 ms and 95% of saves within 17 ms, and the news of 95% of changes reached the phones within 17 ms, through Redis. None of the 42,707 requests failed, and no WebSocket dropped. The server used under a third of one processor, and 80 MB.
- **Finding the limit: up to 2,400 phones, each acting every 1 to 3 seconds**, added over 8 minutes. The server answered at most about 2,500 requests a second. Up to about 1,100 phones (2,100 requests a second), 95% of reads were answered within 100 ms. Past that, requests queued: all 20 of the server's MySQL connections were in use, with requests waiting for one, and the containers were using 9 to 10 of the 12 logical processors. By 1,400 phones, 95% of reads took up to a second, and by 2,400, up to 5 seconds.
- **Past the limit, it slowed down, but stayed correct.** There were no server errors, no news lost and no WebSocket dropped, and every expense and payment sent was saved once: 60,661 and 11,984 of them. The server allows itself 10 seconds to answer, and 3 requests of 1,047,177 waited longer, so they got no answer. Five saves were cut off too, but k6's HTTP client, which is Go's, sent each again under the same `Idempotency-Key`, and got back what the first had saved. As the phones left, it recovered: with 246 left, 95% of reads were answered within 20 ms again.

![Grafana during the run to 2,400 phones: requests a second rise to about 2,500 and level off, while the time to answer, flat near 0 until then, climbs to about 5 seconds for 95% of requests; both fall back as the phones leave](docs/screenshots/load-test.png)

The times at 300 phones are k6's, as the phones saw them. Those in the run to 2,400 are the server's own, from Prometheus. [Tests](#tests) says how to run it.

## How it's online

The [live demo](https://eranos.silentindustries.dev) is the same Docker image, alone, on [Railway](https://railway.com)'s free plan, which needs no card. Railway builds it from the repo's Dockerfile.

- **Just the server.** There's no MySQL, Redis or RabbitMQ beside it, so it keeps the groups in memory, sends no reminders, and serves no metrics. Live updates work, as there's only the one server to pass the news to its browsers. The rest is in the [full setup](#running-it-locally).
- **It sleeps.** On the free plan, a service sleeps 5 to 10 minutes after it last sent anything, and wakes on the next request, so the first page after that can take a while. Sleeping, or a new version going out, forgets every group: **Try an example house** makes one again in a moment.
- **A domain of its own needs a proxy.** Railway's free plan gives a service only an address under `up.railway.app`. [`deploy/cloudflare-worker.js`](deploy/cloudflare-worker.js) is a Cloudflare Worker, also free, that answers for `eranos.silentindustries.dev` and passes each request on to Railway, WebSockets included. Railway, and so the server, then see each request come for Railway's address, not the page's. So `ERANOS_ORIGINS` names the page's: without it, the server would refuse the page's live updates, as coming from another site. The page also goes out marked `no-transform`, so that Cloudflare passes it on as it is, rather than adding its Web Analytics script, which would tell Cloudflare each page's address, and so each group's link.

## Tech stack

- Go 1.27, with the standard library's router and no web framework
- MySQL 8.4 (8.0 or later), with migrations that run as the server starts
- Redis 8.12 pub/sub, carrying live news between servers, and WebSockets (`coder/websocket`)
- RabbitMQ 4.2, for the reminders' queue, with a retry queue and a failed queue
- Web Push written without a library: encryption (RFC 8291) and VAPID signing (RFC 8292)
- Prometheus 3.17, collecting metrics made with its official Go client (`client_golang`), and Grafana 13.4 for the dashboard
- React 19 and TypeScript, built with Vite, with TanStack Query
- Go's own testing package for the server, and Vitest with Testing Library for the app
- k6 2.4 for the load test, with its WebSockets
- Docker: an image of about 42 MB on distroless, and Docker Compose to run everything with one command
- Railway's free plan for the live demo, and a Cloudflare Worker to give it a domain of its own
- GitHub Actions runs the formatting check, `go vet`, the tests with the race detector, `govulncheck`, the app's tests and build, and tries out the image, on every push to `main` and every pull request

## Running it locally

### With Docker

You need only Docker (`winget install Docker.DockerDesktop` on Windows).

1. Get the code, and start the server, the worker, MySQL 8.4, Redis 8.12, RabbitMQ 4.2, Prometheus 3.17 and Grafana 13.4 together:

   ```bash
   git clone https://github.com/Silentt9879/eranos.git
   cd eranos
   docker compose up --build
   ```

2. Open http://127.0.0.1:8080 and start a group. To be someone else in it, open its link in another browser, or in a private window.
3. Open http://127.0.0.1:3000 for the dashboard.

`docker compose down` stops it all and keeps the data, and `docker compose down -v` deletes the data too.

Everything listens only on this computer: MySQL at 127.0.0.1:3306, Redis at 127.0.0.1:6379, RabbitMQ at 127.0.0.1:5672, with its management page at http://127.0.0.1:15672, Prometheus at http://127.0.0.1:9090, and Grafana at http://127.0.0.1:3000. In Prometheus, `sum by (route) (rate(eranos_http_requests_total[5m]))` gives the requests a second on each route. The passwords of MySQL, RabbitMQ and Grafana's `admin` are `eranos`, for local use. To choose others, set `ERANOS_DB_PASSWORD`, `ERANOS_MQ_PASSWORD` and `ERANOS_GRAFANA_PASSWORD` in a `.env` file beside `compose.yaml` before the first start. Set `ERANOS_PUSH_CONTACT` there too (see below).

### Without Docker

You need Go 1.27 or later (`winget install GoLang.Go`) and Node 22 or later (`winget install OpenJS.NodeJS.LTS`).

1. Build the web app:

   ```bash
   cd web
   npm ci
   npm run build
   cd ..
   ```

2. Start the server, serving the app from `web/dist`:

   ```powershell
   $env:ERANOS_WEB_DIR = "web/dist"
   go run ./cmd/eranos
   ```

   (On macOS or Linux, use `export ERANOS_WEB_DIR=web/dist`.)
3. Open http://127.0.0.1:8080. Everything is kept in memory, and is gone when the server stops.

To work on the app, run `npm run dev` in `web` while the server runs. Vite serves the app at http://127.0.0.1:5173, and passes `/api` on to the server, WebSockets included.

The server and the worker take their settings from environment variables:

| Variable | For | What it does |
| --- | --- | --- |
| `ERANOS_MYSQL_DSN` | Both | Keeps the tab in this MySQL database, such as `eranos:secret@tcp(127.0.0.1:3306)/eranos`, instead of in memory. The database must exist (`CREATE DATABASE eranos`), and the server creates its tables, and updates them when a new version needs it |
| `ERANOS_METRICS_ADDR` | Both | Serves metrics for Prometheus at this address, on `/metrics`, such as `127.0.0.1:2112`. Give the worker another, such as `127.0.0.1:2113`, on the same computer. Without it, there are none |
| `ERANOS_ORIGINS` | Server | The app's other addresses, separated by commas, such as `https://eranos.example`: a domain of its own, through a proxy in front of its host. Its pages there may then watch a group live, which pages from any other site may not |
| `ERANOS_REDIS_URL` | Server | Passes live news to the other servers through this Redis, such as `redis://127.0.0.1:6379/0`. Without it, the news stays in the one server |
| `ERANOS_REMINDERS` | Server | `true` when a worker sends reminders, so that the app offers them. It needs MySQL |
| `ERANOS_WEB_DIR` | Server | Serves the built web app from this folder |
| `PORT` | Server | Listens on this port, on every interface. Without it, the server listens on 127.0.0.1:8080 only |
| `ERANOS_AMQP_URL` | Worker | The RabbitMQ that holds the reminders, such as `amqp://eranos:secret@127.0.0.1:5672/` |
| `ERANOS_PUSH_CONTACT` | Worker | A `mailto:` or `https:` address where push services can reach you. Apple's refuses reminders without one, so without it, Safari gets none |
| `ERANOS_REMIND_AFTER` | Worker | To try reminders out: how long someone must have owed money (`2m`, say), instead of a week |
| `ERANOS_REMIND_HOURS` | Worker | To try reminders out: the hours to send them in (`0-24` for any hour), instead of `10-20` |

### Reminders

Reminders need MySQL, and RabbitMQ 4 or later. The worker checks every minute who is due one, puts each on a queue in RabbitMQ, and sends the reminders on the queue. Several workers can run at once. Run one beside the server, with the same database, and tell the server it runs, so that the app offers reminders:

```powershell
# The worker, in one window:
$env:ERANOS_MYSQL_DSN = "eranos:secret@tcp(127.0.0.1:3306)/eranos"
$env:ERANOS_AMQP_URL = "amqp://eranos:secret@127.0.0.1:5672/"
$env:ERANOS_PUSH_CONTACT = "mailto:you@example.com"
go run ./cmd/eranos-worker

# The server, in another:
$env:ERANOS_MYSQL_DSN = "eranos:secret@tcp(127.0.0.1:3306)/eranos"
$env:ERANOS_REMINDERS = "true"
go run ./cmd/eranos
```

Compose already runs the worker. To try reminders there without waiting a week, start it with:

```powershell
$env:ERANOS_REMIND_AFTER = "2m"; $env:ERANOS_REMIND_HOURS = "0-24"
docker compose up -d
```

Browsers offer push only to a page from `https`, or from this computer.

## REST API

There are no accounts or tokens: a group's ID, in its link, is the key. Requests and answers are JSON. Amounts are strings with up to two decimals (`"182.40"`). Dates are `YYYY-MM-DD`, and default to today in Malaysia.

| Method and path | What it does |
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
| `GET /api/push/key` | The key reminders are signed with: `{"key"}` |
| `PUT /api/groups/{group}/members/{member}/reminders` | Reminds someone on a browser: its `PushSubscription`, as JSON |
| `DELETE /api/groups/{group}/members/{member}/reminders` | Stops reminding someone on a browser: `{"endpoint"}` |
| `GET /healthz` | `ok` while the server is up |

```bash
# A house of three
curl http://127.0.0.1:8080/api/groups \
  -H "Content-Type: application/json" \
  -d '{"name": "Sri Petaling house", "members": ["Jay", "Ali", "Mei"]}'

# Jay paid the electricity: split equally, RM60.80 each. Use the IDs the first answer gave.
curl http://127.0.0.1:8080/api/groups/GROUP_ID/expenses \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 1b4e28ba-2fa1-41d2-883f-0016d3cca427" \
  -d '{"description": "Electricity, November", "amount": "182.40", "paidBy": "JAY_ID"}'

# Mei paid the rent: Jay has the big room, so it's split 2:1:1
curl http://127.0.0.1:8080/api/groups/GROUP_ID/expenses \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: 9c5b94b1-35ad-49bb-b118-8e8fc24abf80" \
  -d '{"description": "Rent, December", "amount": "2100", "paidBy": "MEI_ID",
       "split": {"type": "shares", "shares": [{"member": "JAY_ID", "units": 2}, {"member": "ALI_ID", "units": 1}, {"member": "MEI_ID", "units": 1}]}}'

# Who owes whom, and how to settle up
curl http://127.0.0.1:8080/api/groups/GROUP_ID/balances
```

(In PowerShell 7.3 or later, end the lines with a backtick instead of `\`. Windows PowerShell 5.1 runs its own `curl`, and drops the quotes inside the JSON: use PowerShell 7, or Git Bash.)

The balances look like this, below zero for what someone owes, and above zero for what they're owed:

```json
{
  "balances": [
    { "member": "JAY_ID", "amount": "-928.40" },
    { "member": "ALI_ID", "amount": "-585.80" },
    { "member": "MEI_ID", "amount": "1514.20" }
  ],
  "settleUp": [
    { "from": "JAY_ID", "to": "MEI_ID", "amount": "928.40" },
    { "from": "ALI_ID", "to": "MEI_ID", "amount": "585.80" }
  ]
}
```

An expense's `split` is optional; without one it's shared equally by everyone. Otherwise it's one of:

- `{"type": "equal", "members": [ids]}`: equally between some of the group;
- `{"type": "shares", "shares": [{"member", "units"}]}`: in proportion to units, from 1 to 1000 each;
- `{"type": "exact", "amounts": [{"member", "amount"}]}`: given amounts, which must add up to the total.

An expense has a `version`: 1 when it's added, and one more with each change. To change or delete it, send the version you read in an `If-Match` header, as its ETag: `If-Match: "1"`. If someone has changed it since, the answer is 412 and nothing is saved. A change answers with the expense and its new `ETag`, and sent again after it went through, it gets the same answer rather than a 412. A delete answers 204, with no body. Deleted expenses and payments drop out of the lists and the balances. A payment is never changed, so deleting one needs no version: if it was wrong, delete it and record the right one.

The live WebSocket sends `{"type": "changed"}` each time something in the group is saved, and nothing else: to see what changed, read the group again. Read it again each time the connection opens, too, for anything missed while it was closed. Several changes close together may come as one message. The server pings every 30 seconds, and when it stops, it closes the connection with 1001 (going away): connect again, to another server if there is one. From a browser, it accepts a connection only for a page of its own, or at one of its other addresses (`ERANOS_ORIGINS`), as the `Origin` header says.

To have a browser remind someone, subscribe it with its push service, using the server's key as the `applicationServerKey`, and `PUT` what `PushSubscription.toJSON()` gives. Sending it again only updates it. Each person can have up to 10 browsers: an eleventh replaces the one added longest ago. The endpoint must be on the push service of Chrome, Firefox, Edge or Safari. When the server sends no reminders, these three answer 404.

With the web app, the server also serves its pages: `/`, and `/g/{group}`, the address a group's link points to. Each group's page has a web app manifest of its own, at `/g/{group}/manifest.webmanifest`.

Errors come back as `{"error": "..."}` in plain words. The status is 400 for a mistake in the request, 404 for an unknown group, expense or payment, or for reminders on a server that sends none, 409 for a name already in the group, 412 for a change to an expense that someone has changed since, 422 for an `Idempotency-Key` reused with a different request, 428 for a change without `If-Match`, and 503 when no more browsers can watch the group live (100 on each server), or while the server is stopping. A retried request that was already saved gets `200` and the original record, instead of `201`.

## Tests

```bash
go test ./...   # the server's tests
cd web
npm test        # the app's tests
```

With Compose running, the tests that need MySQL, Redis and RabbitMQ run too, rather than being skipped:

```powershell
$env:ERANOS_TEST_MYSQL_DSN = "eranos:eranos@tcp(127.0.0.1:3306)/eranos_test"
$env:ERANOS_TEST_REDIS_URL = "redis://127.0.0.1:6379/0"
$env:ERANOS_TEST_AMQP_URL = "amqp://eranos:eranos@127.0.0.1:5672/"
go test ./...
```

The store's tests leave their data in `eranos_test`, a database Compose keeps for them. The Redis tests use a channel of their own, and the queue's tests make queues of their own, and delete them.

The [load test](#how-it-holds-up-under-load) runs k6 under Compose, against the server there, while Compose is up:

```bash
docker compose run --rm k6                      # 300 phones, for about 6 minutes
docker compose run --rm -e PHONES=1000 k6       # its settings are at the top of loadtest/eranos.js
```

It saves its groups, expenses and payments in the server's database, as the app would. To run it against a server started without Docker, install k6 (`winget install GrafanaLabs.k6`) and run `k6 run loadtest/eranos.js`.

On GitHub, each push to `main`, and each pull request, runs [`ci.yml`](.github/workflows/ci.yml), in three jobs at once:

- **Go:** `gofmt`, `go vet`, and every test with the race detector, against MySQL 8.4, Redis 8.12 and RabbitMQ 4.2, so none are skipped. Then `govulncheck`, for known vulnerabilities in the code Eranos calls.
- **Web app:** its tests, the type check, and the build.
- **Docker image:** builds it, starts everything with Compose, and tries it out. An expense sent twice under one key is saved once, the balances are right, and they still are after the API restarts. The worker must be taking jobs from RabbitMQ. Prometheus must be collecting from the API, the worker and RabbitMQ, and the API's metrics must count the requests by route, with no ID in them. Grafana must have the dashboard, and every query on it must run.

## Where to look

- [`internal/money`](internal/money/money.go) and [`internal/ledger`](internal/ledger/ledger.go): amounts in sen, and splitting, balances and settling up
- [`internal/store`](internal/store): groups, members, expenses and payments, [in memory](internal/store/memory.go) or [in MySQL](internal/store/mysql.go), with the tables in [`migrations`](internal/store/migrations), one change per file
- [`internal/store/storetest`](internal/store/storetest): the tests every store must pass
- [`internal/api`](internal/api/api.go): the REST API, and its WebSocket
- [`internal/live`](internal/live): who watches which group, and news between servers over Redis
- [`internal/web`](internal/web/web.go): serves the web app, with its Content-Security-Policy
- [`internal/remind`](internal/remind): who is due a reminder, what it says, queueing and sending it
- [`internal/queue`](internal/queue/queue.go): jobs kept in RabbitMQ: publishing, retrying, and the failed queue
- [`internal/push`](internal/push/push.go): Web Push: encrypting, signing (VAPID) and sending to push services
- [`internal/metrics`](internal/metrics/metrics.go): serving the metrics, with Go's, the process's and MySQL's; each package's own are in its `metrics.go`
- [`cmd/eranos`](cmd/eranos/main.go) and [`cmd/eranos-worker`](cmd/eranos-worker/main.go): the server and the worker, and their settings
- [`web/src`](web/src): the app, in React and TypeScript: [`GroupPage.tsx`](web/src/GroupPage.tsx), [`AddExpense.tsx`](web/src/AddExpense.tsx), [`live.ts`](web/src/live.ts) and [`reminders.tsx`](web/src/reminders.tsx), with [`money.ts`](web/src/money.ts) keeping amounts exact
- [`Dockerfile`](Dockerfile) and [`compose.yaml`](compose.yaml): the image, and everything together for Docker Compose, with what Prometheus collects in [`docker/prometheus.yml`](docker/prometheus.yml), and Grafana's dashboard in [`docker/grafana/dashboards/eranos.json`](docker/grafana/dashboards/eranos.json)
- [`.github/workflows/ci.yml`](.github/workflows/ci.yml): the checks on each push to `main`, and each pull request
- [`loadtest/eranos.js`](loadtest/eranos.js): the load test, phones doing what the app does
- [`deploy/cloudflare-worker.js`](deploy/cloudflare-worker.js): a Cloudflare Worker to give the live demo a domain of its own, in front of Railway

## Plan

1. Core ledger and REST API, in memory. **Done.**
2. MySQL storage, with migrations, and Docker Compose to run it all with one command. **Done.**
3. A phone-first web app: open the link, see your balance, add an expense in a few taps, fix a mistake, and keep it on the home screen. **Done**, in React and TypeScript.
4. Live updates over WebSockets, so an expense added on one phone shows on the others, with Redis pub/sub to pass the news between servers. **Done.**
5. Reminders: a queue (RabbitMQ) and a worker that nudges anyone who has owed money for a week. **Done**, as phone notifications.
6. GitHub Actions for tests and builds, Prometheus metrics with a Grafana dashboard, and a load test. **Done.**
7. Deploy. **Done**, as a demo on Railway's free plan: see [How it's online](#how-its-online).
