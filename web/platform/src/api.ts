export const API = new URL("../api/platform/", location.href).href;
export async function request(
  path: string,
  method = "GET",
  value?: unknown,
  signal?: AbortSignal,
) {
  const headers: Record<string, string> = {};
  let body: BodyInit | undefined;
  if (value instanceof FormData) body = value;
  else if (value !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(value);
  }
  const r = await fetch(API + path, {
    method,
    headers,
    body,
    credentials: "same-origin",
    signal,
  });
  const v = await r.json();
  if (!r.ok) {
    if ((r.status === 401 || r.status === 428) && !path.startsWith("auth/"))
      window.dispatchEvent(new CustomEvent("jianjia-session-expired"));
    throw new Error(v.error || "请求失败");
  }
  return v;
}
export type LocalUser = {
  id: string;
  username: string;
  display: string;
  role: "admin" | "member" | "viewer";
  channels: string[];
  enabled: boolean;
  last_login: string;
};
