type KeyLike = Pick<KeyboardEvent, "code" | "altKey" | "ctrlKey" | "metaKey">;

/** The index of the page Alt+1 … Alt+9 opens (HUB-UI-PLAN.md §6), if e is one of them for an existing page. */
export function pageFor(e: KeyLike, pages: number): number | undefined {
  // Ctrl+Alt is AltGr on many layouts, which types characters into the focused field.
  if (!e.altKey || e.ctrlKey || e.metaKey) return undefined;
  const n = Number(/^Digit([1-9])$/.exec(e.code)?.[1]);
  return n <= pages ? n - 1 : undefined;
}
