// The browser entry's stand-in for `mermaid` (see vite.web.config.ts). The real library is ~3 MB once inlined into the
// single-file page, and the entry's origin sits behind a home-uplink tunnel: a diagram block keeps the page's own
// fallback (its source plus one muted reason line) instead of making every first load pay for the drawing engine.
const mermaid = {
  initialize(_config?: unknown): void {},
  render(_id: string, _source: string): Promise<{ svg: string }> {
    return Promise.reject(new Error("Diagrams are not drawn in the browser; showing the source."));
  },
};

export default mermaid;
