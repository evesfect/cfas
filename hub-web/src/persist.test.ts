import { describe, expect, it } from "vitest";
import { loadIssuesProject, loadPage, saveIssuesProject, savePage } from "./persist";

const storage = (value: string | null) => ({ getItem: () => value });

const roundTrip = <T,>(save: (s: Pick<Storage, "setItem">, v: T) => void, load: (s: Pick<Storage, "getItem">) => unknown, v: T) => {
  let stored: string | null = null;
  save({ setItem: (_k: string, value: string) => (stored = value) }, v);
  return load(storage(stored));
};

describe("saved choices", () => {
  it("come back as they were saved", () => {
    expect(roundTrip(savePage, loadPage, "issues")).toBe("issues");
    expect(roundTrip(saveIssuesProject, loadIssuesProject, 3)).toBe(3);
    expect(roundTrip(saveIssuesProject, loadIssuesProject, undefined)).toBeUndefined();
  });

  it.each<[string, () => Pick<Storage, "getItem">]>([
    ["nothing saved", () => storage(null)],
    ["not JSON", () => storage("{")],
    ["the wrong type", () => storage("[1]")],
    [
      "storage unavailable",
      () => ({
        getItem: () => {
          throw new Error("denied");
        },
      }),
    ],
  ])("read as nothing saved when %s", (_, s) => {
    expect(loadPage(s())).toBeUndefined();
    expect(loadIssuesProject(s())).toBeUndefined();
  });
});
