import { fileURLToPath } from "node:url";

// 정적 내보내기: `NEXT_EXPORT=1 next build`는 순수 정적 디렉터리를 web/out에 만들며, 그대로
// nginx web 루트 디렉터리에 넣어 실행할 수 있다. 개발(next dev)에서는 이 변수를 설정하지 않아 /api 리버스 프록시와 핫 리로드를 유지한다.
const isExport = process.env.NEXT_EXPORT === "1";
// Vercel demo: 사이트 전체가 mock으로 동작하므로 백엔드도 /api 리버스 프록시도 필요 없다.
const isMock = process.env.NEXT_PUBLIC_MOCK === "1";

// 경로 접두사 센티널(issue #34): 빌드 시 basePath에 기록하고, 서비스 시 Go가 실제 접두사로 치환한다
// (꺼져 있으면 빈 문자열로 치환). web/src/lib/base-path.ts 및 server/admin_prefix.go와 반드시 일치해야 한다.
const PJ_BASE_SENTINEL = "/__PJ_BASE__";

/** @type {import('next').NextConfig} */
const nextConfig = {
  // 상위 디렉터리의 lockfile이 루트 디렉터리 추론과 리소스 경로 생성에 영향을 주지 않게 한다.
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  // LAN IP에서 dev 리소스(HMR)에 접근할 수 있게 허용한다. 필요에 따라 추가하거나 제거한다.
  // dev 단계에서는 임의의 IPv4 출처가 /_next/*와 HMR에 접근하도록 허용한다(LAN IP가 바뀌어도 영향 없음).
  // 주의: Next는 보안상 단독 "*"를 금지하므로 구간별 와일드카드를 써야 한다. "*.*.*.*"는 임의의 IPv4와 일치한다.
  allowedDevOrigins: ["*.*.*.*"],
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  ...(isExport
    ? {
        // 순수 정적 내보내기: Node 런타임이 없고 이미지는 최적화하지 않으며, 각 라우트는 <route>/index.html을 생성한다.
        output: "export",
        images: { unoptimized: true },
        trailingSlash: true,
        // mock 빌드도 정적 내보내기지만 센티널은 넣지 않는다(백엔드가 없어 접두사가 필요 없음).
        ...(isMock
          ? {}
          : {
              basePath: PJ_BASE_SENTINEL,
              env: { NEXT_PUBLIC_BASE_PATH: PJ_BASE_SENTINEL },
            }),
      }
    : isMock
      ? {
          // Vercel mock demo: 백엔드가 없으므로 /api 리버스 프록시가 필요 없다.
          images: { unoptimized: true },
        }
      : {
          // 개발: /api/*를 Go 백엔드로 리버스 프록시한다(기본 :8787, AUTOPENTEST_API로 재정의 가능).
          // 백엔드는 기본적으로 IPv4 loopback에만 바인딩하므로, localhost가 ::1로 먼저 해석되면 연결되지 않을 수 있다.
          async rewrites() {
            const backend = process.env.AUTOPENTEST_API ?? "http://127.0.0.1:8787";
            return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
          },
        }),
};

export default nextConfig;
