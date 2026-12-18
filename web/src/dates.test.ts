import { describe, expect, it } from "vitest";
import { day, today } from "./dates";

describe("dates", () => {
  it("knows today in Malaysia, which is ahead of UTC", () => {
    // 20:30 on 18 December in UTC is 04:30 on the 19th in Malaysia.
    expect(today(new Date("2026-12-18T20:30:00Z"))).toBe("2026-12-19");
    expect(today(new Date("2026-12-18T15:59:00Z"))).toBe("2026-12-18");
  });

  it("writes days for people", () => {
    expect(day("2026-12-19", "2026-12-19")).toBe("Today");
    expect(day("2026-12-01", "2026-12-19")).toBe("1 Dec");
    expect(day("2025-12-31", "2026-12-19")).toBe("31 Dec 2025");
  });
});
