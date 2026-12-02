import { describe, expect, it } from "vitest";
import { defaultAppearance, loadAppearance, parseSchemes, saveAppearance, schemeOf, terminalBackground, xtermTheme, type Scheme } from "./appearance";
import { hubScheme } from "./schemes";

const scheme: Scheme = { ...hubScheme, name: "Mine" };
const json = (v: unknown) => JSON.stringify(v);

function memoryStorage(): Storage {
  const m = new Map<string, string>();
  return {
    getItem: (k) => m.get(k) ?? null,
    setItem: (k, v) => void m.set(k, v),
    removeItem: (k) => void m.delete(k),
    clear: () => m.clear(),
    key: () => null,
    length: 0,
  };
}

describe("parseSchemes", () => {
  it.each([
    ["one Windows Terminal scheme", json(scheme), ["Mine"]],
    ["a list of schemes", json([scheme, { ...scheme, name: "Other" }]), ["Mine", "Other"]],
    ["the schemes of a Windows Terminal settings.json", json({ profiles: {}, schemes: [scheme] }), ["Mine"]],
    ["a scheme without cursor or selection colours", json({ ...scheme, cursorColor: undefined, selectionBackground: undefined }), ["Mine"]],
  ])("reads %s", (_, text, names) => {
    expect(parseSchemes(text).map((s) => s.name)).toEqual(names);
  });

  it.each([
    ["text that is not JSON", "{", /JSON/],
    ["a scheme without a name", json({ ...scheme, name: "" }), /name/],
    ["a scheme missing a colour", json({ ...scheme, brightCyan: undefined }), /brightCyan/],
    ["a colour that is not #rrggbb", json({ ...scheme, red: "red" }), /red/],
    ["a bad optional colour", json({ ...scheme, cursorColor: "#12" }), /cursorColor/],
    ["no schemes at all", json([]), /no scheme/],
  ])("rejects %s", (_, text, message) => {
    expect(() => parseSchemes(text)).toThrow(message);
  });
});

describe("appearance", () => {
  it.each([
    ["nothing saved gives the defaults", null, defaultAppearance],
    ["unreadable data gives the defaults", "{", defaultAppearance],
    ["saved values are kept", json({ ...defaultAppearance, fontSize: 14, opacity: 0.6 }), { ...defaultAppearance, fontSize: 14, opacity: 0.6 }],
    ["a value of the wrong type falls back alone", json({ ...defaultAppearance, fontSize: "big", opacity: 0.6 }), { ...defaultAppearance, opacity: 0.6 }],
    ["an out-of-range opacity falls back", json({ ...defaultAppearance, opacity: 3 }), defaultAppearance],
    ["an invalid imported scheme is dropped", json({ ...defaultAppearance, imported: [scheme, { name: "bad" }] }), { ...defaultAppearance, imported: [scheme] }],
  ])("%s", (_, stored, want) => {
    const storage = memoryStorage();
    if (stored !== null) storage.setItem("hub.appearance.v1", stored);
    expect(loadAppearance(storage)).toEqual(want);
  });

  it("survives a reload", () => {
    const storage = memoryStorage();
    const a = { ...defaultAppearance, scheme: "Mine", imported: [scheme], fontFamily: "Fira Code", cursorStyle: "bar" as const };
    saveAppearance(storage, a);
    expect(loadAppearance(storage)).toEqual(a);
  });

  it.each([
    ["a built-in scheme", "Nord", "Nord"],
    ["an imported scheme", "Mine", "Mine"],
    ["an unknown scheme falls back to the hub's", "Gone", "Hub"],
  ])("finds %s", (_, name, want) => {
    expect(schemeOf({ ...defaultAppearance, scheme: name, imported: [scheme] }).name).toBe(want);
  });

  it("draws the scheme's background behind the terminal at the opacity, and maps purple to magenta", () => {
    expect(terminalBackground({ ...defaultAppearance, scheme: "Mine", imported: [scheme], opacity: 0.5 })).toBe("#1a1a1a80");
    const t = xtermTheme(scheme);
    expect(t.background).toBe("#00000000");
    expect(t.magenta).toBe(scheme.purple);
    expect(t.brightMagenta).toBe(scheme.brightPurple);
    expect(t.cursor).toBe(scheme.cursorColor);
  });
});
