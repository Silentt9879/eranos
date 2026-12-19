import { describe, expect, it } from "vitest";
import { eachOf, fromAPI, parse, rm, splitEqually, toAPI } from "./money";

describe("parse", () => {
  // The same cases as the server's TestParse, so the app refuses exactly
  // what the server would.
  it("reads amounts as people type them", () => {
    const good: Record<string, bigint> = {
      "12": 1200n,
      "12.5": 1250n,
      "12.50": 1250n,
      "0.05": 5n,
      "0": 0n,
      " 7.10 ": 710n,
      "RM12.50": 1250n,
      "rm 3": 300n,
      "9999999999.99": 999_999_999_999n,
      "0000000012.30": 1230n,
      "1234567890": 123_456_789_000n,
      "1234567890.01": 123_456_789_001n,
      "RM  1234567890": 123_456_789_000n,
    };
    for (const [text, want] of Object.entries(good)) {
      expect(parse(text), text).toBe(want);
    }
  });

  it("refuses what the server refuses", () => {
    for (const text of ["", "RM", ".5", "12.", "12.345", "-1", "+1", "1,000", "1e3", "12.5.0", "abc", "12 50", "10000000000"]) {
      expect(parse(text), text).toBeNull();
    }
  });
});

describe("formatting", () => {
  it("writes amounts the way the API takes them", () => {
    expect(toAPI(0n)).toBe("0.00");
    expect(toAPI(5n)).toBe("0.05");
    expect(toAPI(1250n)).toBe("12.50");
    expect(toAPI(-305n)).toBe("-3.05");
  });

  it("writes amounts for people, with thousands marked", () => {
    expect(rm(151420n)).toBe("RM1,514.20");
    expect(rm(-92840n)).toBe("-RM928.40");
    expect(rm(999_999_999_999n)).toBe("RM9,999,999,999.99");
    expect(rm(7n)).toBe("RM0.07");
  });

  it("reads the API's amounts, negative ones too, without a float", () => {
    expect(fromAPI("-928.40")).toBe(-92840n);
    expect(fromAPI("1514.20")).toBe(151420n);
    // 0.1 + 0.2 is 0.30000000000000004 as floats, but not in sen.
    expect(fromAPI("0.10") + fromAPI("0.20")).toBe(fromAPI("0.30"));
    expect(() => fromAPI("12.3.4")).toThrow();
  });
});

describe("eachOf", () => {
  it("says what each pays, as the server splits it", () => {
    expect(eachOf(18240n, 3)).toBe("RM60.80 each");
    expect(eachOf(1000n, 3)).toBe("RM3.33 or RM3.34 each");
    expect(eachOf(1000n, 0)).toBe("");
  });
});

describe("splitEqually", () => {
  it("splits as the server does, on the server's own cases", () => {
    // internal/ledger's TestSplitEqual.
    expect(splitEqually(900n, 3)).toEqual([300n, 300n, 300n]);
    expect(splitEqually(1000n, 3)).toEqual([334n, 333n, 333n]);
    expect(splitEqually(1001n, 3)).toEqual([334n, 334n, 333n]);
    expect(splitEqually(1250n, 1)).toEqual([1250n]);
    expect(splitEqually(1n, 3)).toEqual([1n, 0n, 0n]);
  });
});
