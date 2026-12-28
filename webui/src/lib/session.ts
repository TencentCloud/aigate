// token 只放 sessionStorage：关标签页即失效，也不给 CSRF 留口子。
const TOKEN_KEY = "aigate.ui.token";

// CSRF token 只保存在内存：刷新页面后由 AuthGuard 重新向 /api/user/me 获取。
let csrfToken: string | null = null;

export function getToken(): string | null {
  return sessionStorage.getItem(TOKEN_KEY);
}

export function setToken(token: string) {
  sessionStorage.setItem(TOKEN_KEY, token);
}

export function clearToken() {
  sessionStorage.removeItem(TOKEN_KEY);
}

export function getCSRFToken(): string | null {
  return csrfToken;
}

export function setCSRFToken(token: string) {
  csrfToken = token || null;
}

export function clearCSRFToken() {
  csrfToken = null;
}
