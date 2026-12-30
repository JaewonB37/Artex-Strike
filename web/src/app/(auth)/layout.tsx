import type { Metadata } from "next";
import type { ReactNode } from "react";

// 인증 페이지(로그인/초기화)는 공인망에서 비밀번호 없이 볼 수 있는 유일한 화면이다. 문서 제목과 보이는
// 문구는 모두 중립적으로 쓰고 제품명을 넣지 않는다. 배포 정체의 핑거프린트 방지는 이 계층에서 시작한다.
export const metadata: Metadata = {
  title: "Console",
  description: "Sign in",
};

export default function AuthLayout({ children }: { readonly children: ReactNode }) {
  return <>{children}</>;
}
