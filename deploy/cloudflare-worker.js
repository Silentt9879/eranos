// A Cloudflare Worker that serves apps hosted on Railway's free plan at
// addresses of their own. Railway's free plan gives a service only an
// address under up.railway.app, so this Worker answers for the domain's
// names and passes each request on to the app's Railway address, as it came.
//
// To use it, make a Worker in Cloudflare's dashboard, paste this file in,
// and add each address below to it as a Custom Domain. Cloudflare then
// makes the DNS record and the certificate for it.
//
// Railway sees the request come for its own address, not this one. So an
// app that builds links from the address it's asked for must be told the
// other one: Eranos takes it in ERANOS_ORIGINS, for its live updates, and
// Kairos in APP_URL, for its links.

const apps = {
  "eranos.silentindustries.dev": "https://eranos-production.up.railway.app",
  "kairos.silentindustries.dev": "https://kairosbills.up.railway.app",
};

export default {
  async fetch(request) {
    const url = new URL(request.url);
    const app = apps[url.hostname];
    if (!app) {
      return new Response("Not found", { status: 404 });
    }
    // Everything goes on as it came, WebSocket upgrades included: the
    // method, the headers and the body. Redirects go back to the browser.
    return fetch(new Request(new URL(url.pathname + url.search, app), request), { redirect: "manual" });
  },
};
