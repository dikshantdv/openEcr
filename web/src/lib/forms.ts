/** An http(s) URL; unlike antd's "url" type it accepts bare container names like http://cache:5000. */
export const httpUrl = (message = "Enter an http(s) URL") => ({
  validator: (_: unknown, v: string) => {
    if (!v) return Promise.resolve();
    try {
      const u = new URL(v);
      if ((u.protocol === "http:" || u.protocol === "https:") && u.hostname) return Promise.resolve();
    } catch {
      /* fall through */
    }
    return Promise.reject(new Error(message));
  },
});
