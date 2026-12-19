// Eranos's service worker. It does one thing: show the reminders that the
// server sends through the browser's push service, and open the group when
// one is tapped. It keeps nothing for offline use: the app needs the server.

self.addEventListener("push", (event) => {
  let data = {};
  try {
    const sent = event.data.json();
    if (sent && typeof sent === "object") {
      data = sent;
    }
  } catch {
    // Empty, or unreadable: browsers expect a notification for every push
    // all the same.
  }
  const text = (v) => (typeof v === "string" ? v : "");
  const tag = text(data.tag);
  event.waitUntil(
    self.registration.showNotification(text(data.title) || "Eranos", {
      body: text(data.body),
      icon: "/icon-192.png",
      // A newer reminder replaces an older one still showing, and is still
      // announced.
      ...(tag ? { tag, renotify: true } : {}),
      data: { url: page(data.url) },
    }),
  );
});

// page keeps a tap on this site: only a path on it is opened.
function page(url) {
  return typeof url === "string" && url.startsWith("/") && !url.startsWith("//") && !url.includes("\\") ? url : "/";
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = new URL(page(event.notification.data?.url), self.location.origin).href;
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      const open = windows.find((w) => w.url === url);
      return open ? open.focus() : self.clients.openWindow(url);
    })(),
  );
});
