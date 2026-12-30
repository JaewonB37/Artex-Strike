import { Card, CardContent } from "@/components/ui/card";
import { tfNow } from "@/lib/i18n/now";

export function StatTile({ label, value, hint, tone }: { label: string; value: string; hint?: string; tone?: string }) {
  return (
    <Card size="sm" className="gap-1">
      <CardContent>
        <p className="text-muted-foreground text-xs">{label}</p>
        <p className={`font-semibold text-lg ${tone === "red" ? "text-destructive" : ""}`}>{value}</p>
        {hint && <p className={`text-xs ${tone === "red" ? "text-destructive" : "text-muted-foreground"}`}>{hint}</p>}
      </CardContent>
    </Card>
  );
}

// formatBacklog는 적체 밀리초를 사람이 이해하기 쉬운 단위로 렌더링한다.
export function formatBacklog(ms: number): string {
  if (!ms) return "—";
  if (ms < 60_000) return tfNow("ntf.i055", "{ms}초", { ms: Math.round(ms / 1000) });
  if (ms < 3_600_000) return tfNow("ntf.i056", "{000}분", { "000": Math.round(ms / 60_000) });
  return tfNow("ntf.i057", "{tofixed}시간", { tofixed: (ms / 3_600_000).toFixed(1) });
}
