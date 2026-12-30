"use client";

import Link from "next/link";

import { BookOpenIcon, CircleHelpIcon, RadarIcon, ShieldCheckIcon, TerminalIcon } from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { tfNow } from "@/lib/i18n/now";

const FLOW = [
  {
    title: tfNow("shell.i034", "1. LLM 설정"),
    body: tfNow(
      "shell.i035",
      "시스템 → LLM: 키를 입력하면 바로 사용 가능, 저장 후 「활성화」를 클릭하세요. 쿼터 탭에서 각 공급자 요금제/잔액을 볼 수 있고, 「비전 테스트」로 비전 모델을 확인할 수 있습니다.",
    ),
    href: "/system/llm",
    action: tfNow("shell.i036", "설정하기"),
  },
  {
    title: tfNow("shell.i037", "2. 작업 생성"),
    body: tfNow("shell.i038", "작업 → 새 작업: 목표, 범위, 수용 기준을 명확히 작성하세요. 대상 회사/자산 범위가 권한 경계를 정합니다."),
    href: "/function/tasks",
    action: tfNow("shell.i039", "작업 만들기"),
  },
  {
    title: tfNow("shell.i040", "3. 자율 실행"),
    body: tfNow(
      "shell.i041",
      "작업 상세에서 「자율 추진」을 여세요. planner가 인텐트를 할당하고 worker가 실행하며 증거/트래픽이 자동 기록됩니다. 방향 수정은 상단 「계획 교정」을 사용하세요.",
    ),
    href: "/function/tasks",
    action: tfNow("shell.i042", "작업 열기"),
  },
  {
    title: tfNow("shell.i043", "4. 검토 및 보고"),
    body: tfNow("shell.i044", "발견: triage/검토로 증거를 확인하세요. 트래픽 페이지에서 각 요청/응답을 다시 볼 수 있고, 도구 실행 페이지에서 모든 명령을 집계합니다."),
    href: "/function/findings",
    action: tfNow("shell.i045", "발견 보기"),
  },
];

const MAP = [
  {
    name: tfNow("shell.i046", "작업 및 실행"),
    desc: tfNow("shell.i047", "planner/worker, 인텐트, 계획 교정, 도구 실행 기록"),
    href: "/function/tasks",
  },
  {
    name: tfNow("shell.i048", " egress 및 프록시"),
    desc: tfNow("shell.i049", "프록시 풀, Clash 노드, SSH 점프, 엄격한 egress"),
    href: "/system/proxypool",
  },
  {
    name: tfNow("vi.title", "취약점 인텔리전스"),
    desc: tfNow("shell.i050", "CVE/KEV/PoC 검색, EPSS, nuclei 템플릿"),
    href: "/system/vulnintel",
  },
  {
    name: tfNow("nav.c2", "리스너 / C2"),
    desc: tfNow("shell.i051", "리스너와 세션, Agent 보고 및 egress 회신"),
    href: "/system/c2",
  },
  {
    name: tfNow("nav.knowledge", "지식 베이스"),
    desc: tfNow("shell.i052", "planner가 참조하는 방법론과 작업 경험 축적"),
    href: "/system/knowledge",
  },
  {
    name: tfNow("nav.hostenv", "호스트 환경"),
    desc: tfNow("shell.i053", "호스트 도구 설치/점검, 작업 자격 증명 풀"),
    href: "/system/hostenv",
  },
];

export default function HelpPage() {
  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-4 md:p-6">
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <CircleHelpIcon className="size-5" /> {tfNow("shell.i159", "빠른 시작 및 도움말")}
          </CardTitle>
          <p className="text-muted-foreground text-sm">
            {tfNow("shell.i160", "포준 = AI 독립 침투 테스트 플랫폼: 기획자/워커 다중 에이전트 발전, 프로세스 전반에 걸쳐 증거와 트래픽의 흔적을 남깁니다. 서면으로 승인된 테스트 범위만 해당됩니다.")}
          </p>
        </CardHeader>
        <CardContent className="grid gap-3 sm:grid-cols-2">
          {FLOW.map((s) => (
            <div key={s.title} className="rounded-lg border p-3">
              <div className="mb-1 flex items-center justify-between gap-2">
                <span className="font-medium text-sm">{s.title}</span>
                <Button asChild size="sm" variant="ghost" className="h-7 px-2">
                  <Link href={s.href}>{s.action}</Link>
                </Button>
              </div>
              <p className="text-muted-foreground text-xs leading-relaxed">{s.body}</p>
            </div>
          ))}
        </CardContent>
      </Card>

      <Alert>
        <ShieldCheckIcon />
        <AlertTitle>{tfNow("shell.i054", "보안 및 권한 경계")}</AlertTitle>
        <AlertDescription>
          {tfNow("shell.i161", "서면 승인 범위 내의 자산만 테스트됩니다. 작업 범위(task_scope)는 유일한 권한 부여 경계입니다. 자격 증명은 저장소에 입력되고 감사를 위해 값이 기록됩니다. 모든 명령은 흔적을 남깁니다. 엄격한 내보내기가 활성화되면 대상 트래픽이 실제 IP 직접 연결에서 누출되지 않습니다. 플랫폼에서 생성된 아티팩트를 승인되지 않은 대상에게 전달하지 마십시오.")}
        </AlertDescription>
      </Alert>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <RadarIcon className="size-4" /> {tfNow("shell.i162", "기능 맵")}
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-2 sm:grid-cols-2">
          {MAP.map((m) => (
            <Link key={m.name} href={m.href} className="rounded-md border p-3 transition-colors hover:bg-muted/50">
              <div className="font-medium text-sm">{m.name}</div>
              <div className="text-muted-foreground text-xs">{m.desc}</div>
            </Link>
          ))}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <BookOpenIcon className="size-4" /> {tfNow("shell.i163", "자주 묻는 질문")}
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          <Faq q={tfNow("shell.i055", "페이지에 「LLM 미구성」이 표시됨")}>
            {tfNow("shell.i164", "시스템 → LLM으로 구성을 추가하고 활성화합니다. 모델이 오류를 보고하는 경우 \"로그\"로 이동하여 오류 분류 및 장애 조치 기록을 확인하세요.")}
          </Faq>
          <Faq q={tfNow("shell.i056", "프록시 풀이 전부 사용 불가로 표시됨")}>
            {tfNow("shell.i165", "먼저 \"시스템 → 에이전트 풀\"에 남아 있는 최근 오류/회로 중단을 살펴보세요. 헬스체크 대상은 변경될 수 있습니다. 에이전트 풀을 저장해도 퓨즈 상태는 지워지지 않습니다. 녹음 에이전트가 작동하지 않으면 콘센트는 자동으로 풀/글로벌로 대체됩니다. 엄격 모드에서는 사용 가능한 콘센트가 없으면 직접 연결 대신 실패합니다.")}
          </Faq>
          <Faq q={tfNow("shell.i057", "계획 방향을 바꾸고 싶음")}>
            {tfNow("shell.i166", "작업 세부정보 → \"계획 수정\": 우선순위 조정, 대기 중인 인텐트 일시중지/재개, 실행 인텐트 수정/종료; 기획자는 여전히 유일한 인텐트 작성자입니다.")}
          </Faq>
          <Faq q={tfNow("shell.i058", "LLM 쿼터 카드에 수치가 표시되지 않음")}>
            {tfNow("shell.i167", "할당량 탭은 기본적으로 템플릿(DeepSeek/OpenRouter/Zhipu/New API 등)과 base_url을 자동으로 식별하거나 수동으로 선택할 수 있습니다. OAuth/환승역 토큰이 필요한 템플릿은 \"할당량 설정\"에 붙여넣고 토큰은 저장소에만 저장됩니다. 쿼리 실패는 모델 호출에 영향을 주지 않습니다.")}
          </Faq>
        </CardContent>
      </Card>

      <p className="flex items-center gap-1 text-muted-foreground text-xs">
        <TerminalIcon className="size-3.5" /> {tfNow("shell.i168", "추가 정보: 'docs/' 웨어하우스 아래에 배포 매뉴얼과 사용 지침이 있습니다.")}
      </p>
    </div>
  );
}

function Faq({ q, children }: { q: string; children: React.ReactNode }) {
  return (
    <div className="rounded-md border p-3">
      <div className="mb-1 font-medium">
        <Badge variant="secondary" className="mr-2">
          Q
        </Badge>
        {q}
      </div>
      <div className="text-muted-foreground text-xs leading-relaxed">{children}</div>
    </div>
  );
}
