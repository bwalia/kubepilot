/**
 * "Login with OpsAPI": when the server answers 401 with X-KubePilot-Login
 * (the session expired or was signed out), send the page to the sign-in page
 * and come back here afterwards. Servers using plain Basic/Bearer auth never
 * send the header, so nothing changes for them.
 */
export const LOGIN_HEADER = "x-kubepilot-login";

let redirecting = false;

export function redirectToLogin(loginPath: string | null | undefined): void {
  if (typeof window === "undefined" || redirecting) return;
  // Only ever a path on this site.
  if (!loginPath || !loginPath.startsWith("/") || loginPath.startsWith("//")) return;
  redirecting = true;
  const next = window.location.pathname + window.location.search + window.location.hash;
  window.location.assign(`${loginPath}?next=${encodeURIComponent(next)}`);
}

/** Wrap window.fetch once so fetch()-based calls get the same behaviour as axios. */
export function installFetchLoginRedirect(): void {
  if (typeof window === "undefined") return;
  const w = window as typeof window & { __kpFetchWrapped?: boolean };
  if (w.__kpFetchWrapped) return;
  w.__kpFetchWrapped = true;
  const original = window.fetch.bind(window);
  window.fetch = async (...args: Parameters<typeof fetch>) => {
    const res = await original(...args);
    if (res.status === 401) redirectToLogin(res.headers.get(LOGIN_HEADER));
    return res;
  };
}
