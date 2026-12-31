const currentYear = new Date().getFullYear();

// 문서 제목과 설명은 공인망에서 인증 없이 얻을 수 있는 핑거프린트 표면이다(루트 경로 / 404 페이지에 모두 들어감).
// 중립을 유지하고, 제품명은 로그인 후 화면에만 나온다(보인다면 이미 인증을 통과한 것).
//
// 주의: 여기에는 더 이상 version이 없다. 손으로 적은 2.2.0은 바이너리 버전과도 프런트엔드 빌드 세대와도 무관한데
// 페이지에서 "버전"으로 받아들여져 문제 해결을 그르쳤다. 서버 버전은 /api/version, 프런트엔드 세대는
// <meta name="artex-strike-build">을 쓴다.
export const APP_CONFIG = {
  name: "Artex Strike",
  copyright: `© ${currentYear}, Artex Strike.`,
  meta: {
    title: "Artex Strike Console",
    description: "Authorized security operations console",
  },
};
