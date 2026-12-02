// jsdom does no layout, so it has no ResizeObserver; the resizable panels need one to mount.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
};
