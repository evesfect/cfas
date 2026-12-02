export interface Rect {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

/** Returns the IDs of the windows the lasso touches (HUB-UI-PLAN.md §5.7). */
export function touched(lasso: Rect, windows: { id: string; rect: Rect }[]): string[] {
  return windows
    .filter(({ rect }) => lasso.left <= rect.right && lasso.right >= rect.left && lasso.top <= rect.bottom && lasso.bottom >= rect.top)
    .map((w) => w.id);
}
