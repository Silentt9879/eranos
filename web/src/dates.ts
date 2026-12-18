// Days are "YYYY-MM-DD" in Malaysian time, as the server keeps them.

/** today is today's date in Malaysia, wherever the phone is. */
export function today(now = new Date()): string {
  // en-CA writes dates as YYYY-MM-DD.
  return new Intl.DateTimeFormat("en-CA", {
    timeZone: "Asia/Kuala_Lumpur",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(now);
}

/** day writes a date for people: "Today", "18 Dec", or "18 Dec 2025" in
 * another year. */
export function day(date: string, now = today()): string {
  if (date === now) {
    return "Today";
  }
  const [y = 0, m = 1, d = 1] = date.split("-").map(Number);
  return new Intl.DateTimeFormat("en-GB", {
    day: "numeric",
    month: "short",
    year: date.slice(0, 4) === now.slice(0, 4) ? undefined : "numeric",
    timeZone: "UTC",
  }).format(new Date(Date.UTC(y, m - 1, d)));
}
