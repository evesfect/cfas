/**
 * Decides when a terminal's new size goes to the hub. While a pointer is down (dragging a
 * separator) sizes are held and sent once when it is released, so a drag resizes the
 * session's terminal once instead of making it redraw for every pixel.
 */
export class ResizeGate {
  private held = new Set<string>();
  private down = false;

  /** Returns the terminals to send now. */
  resized(id: string): string[] {
    if (!this.down) return [id];
    this.held.add(id);
    return [];
  }

  pointerDown() {
    this.down = true;
  }

  /** Returns the terminals resized during the drag. */
  pointerUp(): string[] {
    this.down = false;
    const ids = [...this.held];
    this.held.clear();
    return ids;
  }
}
