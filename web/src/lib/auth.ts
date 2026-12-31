const TOKEN_KEY = "artex_strike_token";
const COOKIE_MAX_AGE = 7 * 24 * 60 * 60; // 7일(초)

export interface CurrentUser {
  id: string;
  name: string;
  username: string;
  email: string;
  avatar: string;
  role: string;
}

export const auth = {
  getToken(): string | null {
    if (typeof window === "undefined") return null;
    // Mock demo: 실제 로그인이 없으므로 가짜 token을 반환해 라우트 가드를 통과시키고 바로 메인 화면으로 들어간다.
    // localStorage["artex_strike_token.mock-logout"]="1"을 쓰면 「로그아웃됨」을 흉내 내어 로그인 페이지를 미리 볼 수 있다.
    if (localStorage.getItem(`${TOKEN_KEY}.mock-logout`) === "1") return localStorage.getItem(TOKEN_KEY);
    return localStorage.getItem(TOKEN_KEY) ?? (process.env.NEXT_PUBLIC_MOCK === "1" ? "mock-demo" : null);
  },

  setToken(token: string): void {
    localStorage.setItem(TOKEN_KEY, token);
    // cookie도 함께 기록하여 Next.js middleware가 서버에서 읽을 수 있게 한다
    document.cookie = `${TOKEN_KEY}=${encodeURIComponent(token)}; path=/; max-age=${COOKIE_MAX_AGE}; SameSite=Lax`;
  },

  clearToken(): void {
    localStorage.removeItem(TOKEN_KEY);
    document.cookie = `${TOKEN_KEY}=; path=/; max-age=0`;
  },

  // JWT payload의 sub 필드에서 현재 사용자를 파싱한다. 표시에만 쓰고 서명은 검증하지 않는다.
  getCurrentUser(): CurrentUser | null {
    const token = this.getToken();
    if (!token) return null;
    try {
      const parts = token.split(".");
      if (parts.length !== 3) return null;
      // base64url → base64
      const payload = JSON.parse(atob(parts[1].replace(/-/g, "+").replace(/_/g, "/")));
      const username: string = payload.sub ?? "ARTEX";
      return { id: "1", name: username, username, email: "", avatar: "", role: "operator" };
    } catch {
      return null;
    }
  },
};
