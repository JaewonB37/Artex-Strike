import { tfNow } from "./i18n/now.ts";
import type { NewAssetType } from "@/lib/types";

const ASSET_TYPE_LABELS: Record<NewAssetType, string> = {
  app: tfNow("dashboard.asset.app", "앱"),
  endpoint: tfNow("assets.i001", "인터페이스"),
  ip: "IP",
  root_domain: tfNow("dashboard.asset.rootDomain", "루트 도메인"),
  service: tfNow("dashboard.asset.service", "서비스"),
  subdomain: tfNow("dashboard.asset.subdomain", "서브도메인"),
};

const TASK_ASSET_SOURCE_LABELS: Record<string, string> = {
  agent: tfNow("lib.i028", "Agent 발견"),
  anchor: tfNow("lib.i029", "블랙보드 앵커"),
  api: tfNow("lib.i030", "자산 API"),
  company: tfNow("lib.i031", "기업 연관"),
  legacy: tfNow("lib.i032", "이력 연관"),
  manual: tfNow("lib.i033", "수동 추가"),
  system: tfNow("lib.i034", "시스템 연관"),
  task: tfNow("lib.i035", "작업 초기화"),
};

export function taskAssetTypeLabel(type: NewAssetType): string {
  return ASSET_TYPE_LABELS[type];
}

export function taskAssetSourceLabel(source: string): string {
  return TASK_ASSET_SOURCE_LABELS[source] ?? source;
}
