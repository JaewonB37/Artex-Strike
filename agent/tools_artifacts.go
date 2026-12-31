package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
)

// ArtifactRecorder는 host(server)가 구현한다: 경로 경계와 한도를 검증하고, 작업 첨부
// 디렉터리로 복사한 뒤 DB에 저장한다. agent는 "작업 디렉터리의 파일을 내놓는 것"만 맡고 첨부 저장소에 직접 쓰지 않는다.
type ArtifactRecorder interface {
	RecordArtifact(taskID, findingID int64, runDir, relPath, name, kind, sourceURL, note string) (*db.TaskArtifact, error)
}

// ListTaskArtifacts는 host가 주입하는 첨부 목록 읽기다(agent 도구용). nil = 사용 불가.
var ListTaskArtifacts func(taskID string) ([]db.TaskArtifact, error)

// TaskArtifactQuota는 host가 주입하는 할당량 읽기다(#50): list_artifacts 출력에
// 사용량/상한을 함께 돌려주어, 모델이 save_evidence 상한에 닿기 전에 남은 공간을 알고 닿은 뒤에는 사실대로 보고하게 한다.
var TaskArtifactQuota func(taskID string) (count int, bytes int64, maxCount int, maxBytes int64)

// FindingTaskID는 host가 주입한다: 취약점 ID로 소속 작업을 역조회한다(v0.4.20).
// reporter의 chat 도구 세트에는 작업 컨텍스트가 없어, 모델이 넘긴 finding_id로 작업을 찾는다.
var FindingTaskID func(findingID int64) (string, error)

// artifactGuidance는 worker system prompt에 주입된다: 스크린샷과 증거 보관의 시점 규율
// (v0.5.0). 보고서에 "사진이 있으려면" worker가 알맞은 순간에 스크린샷을 찍어 등록해야 한다.
const artifactGuidance = `

━━ 증거 첨부(스크린샷 / 데이터 샘플 / 로그) ━━
취약점을 확인했거나 핵심 증거를 얻으면 **결론을 증명할 수 있는 원본 자료**를 작업 첨부로 등록합니다:
- 스크린샷: browser/playwright 도구로 대상 페이지에 접근해 캡처하거나(로그인 후 데이터 목록, 관리자 화면, IDOR 권한 우회 페이지, 업로드/다운로드 결과, 명령 반향 페이지), chromium headless로 대체합니다:
  ` + "`chromium --headless --disable-gpu --screenshot=<작업 디렉터리 내 경로>.png --window-size=1440,900 '<URL>'`" + `
  캡처한 뒤 save_evidence로 등록하고, note에 "어느 시스템의 어떤 페이지이며 무엇을 증명하는지"를 분명히 씁니다(이것이 보고서 그림 설명이 됨).
- 데이터 샘플(v0.4.34 원문 보존 정책): 우리는 1차 당사자로서 공식 기관에 직접 제출하므로, **증거는 원형 그대로 보존해야 하며 어떤 필드도 마스킹/흐림/덧칠/덮어쓰기를 금지합니다**(주민등록번호, 얼굴, 휴대폰 번호, 계정, 비밀번호, 자격 증명 등 모두 원문 유지) — 마스킹은 추적성과 취약점 판정을 훼손합니다. 데이터 샘플은 증명에 충분한 행 수(예: 앞 100건 또는 모든 핵심 필드를 포함)를 남기는 것을 권장합니다. 핵심 데이터 세트(내보낸 CSV/JSON/Excel)는 통째로 작업 디렉터리에 저장해 첨부로 등록할 수 있습니다(작업 첨부 상한 300건/500MB에 주의, 초과 시 핵심 샘플+목록을 우선 보존).
- **원문은 강제 요구 사항입니다**: reporter가 보고서를 쓰거나 worker가 fact/evidence를 쓸 때 실제 데이터 원값을 인용하고(필드 값 일부 발췌 가능) "***" 마스크로 대체하지 마세요. 기밀인 것은 플랫폼 자체의 LLM/Shodan/Censys key 같은 운영 설정이지 대상 데이터가 아닙니다.
- **데이터 세트는 반드시 디스크에 저장(v0.4.41)**: 미인증 데이터 API를 확인하면 【전체 원본 응답】을 이 의도의 작업 디렉터리에 저장하고(curl -o dataset.json; 20MB를 넘으면 페이지/시간 창별로 여러 파일로 받거나 gzip 압축), save_evidence로 kind=data로 등록합니다 — note에 레코드 수, 필드 목록, 시간 범위를 분명히 씁니다. 몇 건 샘플만 잘라 두고 전체를 저장하지 않던 방식은 폐기되었습니다: "데이터를 가장 많이 확보"했다는 것은 바로 이 데이터 세트 파일을 말합니다. 보고서에서는 ![데이터 세트](artifact:<id>)로 인용합니다.
- 데이터 파일은 페이지의 「증거 첨부 → 데이터」 분류에서 【온라인으로 읽을 수 있으며】(JSON/CSV는 자동으로 표로 변환) 더 이상 다운로드만 가능한 것이 아닙니다.
- 로그/HTML/JSON: 명령 출력, API 원본 응답, 페이지 소스를 .txt/.json/.html로 저장한 뒤 등록합니다.
- 취약점마다 핵심 스크린샷을 최소 1장 등록합니다(캡처할 수 있다면). 캡처할 수 없으면(브라우저 없음/비 HTTP) 건너뛰고 증거에 이유를 설명하며 위조하지 마세요.
- 등록 시 finding_id(report_finding이 반환한 독립 취약점 ID)를 넘겨야 그 취약점의 상세 페이지와 단일 취약점 보고서에 이 이미지가 표시됩니다. 작업 수준 자료(대상 첫 페이지 등)는 넘기지 않습니다.

━━ 스토리지 버킷 / 파일 읽기 / 업로드 유형 취약점: 사진이 곧 증거 ━━
"스토리지 버킷을 얻음 / 파일을 읽을 수 있음"만 쓰는 것은 증명이 아니며, **가져온 파일 자체를 반드시 증거로 남겨야 합니다**:
1. bucket/API에서 핵심 파일 샘플 5–9개를 내려받아(사진 우선: 영수증, 결재 문서, 경비 청구서, 채팅 스크린샷, 신분증 사진 등) 작업 디렉터리에 저장합니다(파일명이 URL 인코딩되어 있으면 먼저 읽을 수 있는 이름으로 디코딩).
2. 표시 방식은 스스로 판단합니다(**적게 합치고, 비율 유지, 고해상도**; 3×3 작은 칸 콜라주는 세부가 보이지 않으니 쓰지 마세요):
   - 1장이고 선명함 → 단일 이미지를 원해상도로 등록(note에 bucket/경로 + 파일명 + 무엇을 증명하는지).
   - 2장 → 나란히 한 장으로 합침(각각 높이 1000으로 비율 축소).
   - 3–4장 → 2×2로 한 장(각각 높이 800으로 비율 축소).
   - 4장 초과 → 여러 콜라주로 나눔(각 2–4장, 파일명 montage-1.png, montage-2.png…). "대량"을 증명하려면 파일 목록 한 장을 추가(ls 출력을 .txt로 저장).
   - 세로로 긴 스크린샷(가로세로비 < 1:1.6, 텍스트 위주) → 단독 등록 또는 2장 나란히, 콜라주 시 큰 크기(높이 1200)로 하고 작은 칸에 넣지 마세요.
   - 각 이미지 하단에 **실제 파일명 워터마크**를 넣습니다(URL 인코딩은 먼저 디코딩; 한글 글꼴은 ` + "`/usr/share/fonts/truetype/nanum/NanumGothic.ttf`" + `):
   예시 명령(2장 나란히; 3–4장도 같은 방식: 두 장씩 +append한 뒤 -append):
font=/usr/share/fonts/truetype/nanum/NanumGothic.ttf
for f in a.jpg b.jpg; do
  label=$(basename "$f")
  magick "$f" -auto-orient -resize x1000     -gravity south -background '#000000a8' -splice 0x36     -fill white -pointsize 22 -font "$font"     -annotate +0+9 "$label" "wm_$(basename "$f")"
done
magick wm_a.jpg wm_b.jpg +append montage.png
   - 단일 이미지에 워터마크 넣기:
     ` + "`magick in.jpg -gravity south -background '#000000a8' -splice 0x36 -fill white -pointsize 22 -font /usr/share/fonts/truetype/nanum/NanumGothic.ttf -annotate +0+9 'filename.jpg' out.png`" + `
   - **흐림/마스킹 금지**(v0.4.34): 신분증, 얼굴, 휴대폰 번호, 자격 증명 등 민감 정보는 공식 기관이 취약점의 실재성을 검증하는 핵심이므로 모두 원형대로 등록합니다. 샘플 파일 자체가 너무 클 때만 원해상도 기준으로 압축합니다(내용은 바꾸지 않음).
3. 등록 시 source_url(bucket의 객체 URL)과 finding_id를 함께 넘기고, note에 샘플 수를 적습니다. 보고서에서는 ![설명](artifact:<id>)로 인용하고 그림 설명에 bucket/파일과 "샘플 N장"을 분명히 씁니다.`

// saveEvidence는 작업 디렉터리의 파일을 작업 첨부로 등록한다.
func (t *ToolSet) saveEvidence() actool.CoreTool {
	return writeTool("save_evidence",
		"작업 디렉터리의 증거 파일을 작업 첨부로 등록합니다(스크린샷 / 데이터 샘플 / 로그 / HTML / JSON). 보고서와 함께 증거 패키지로 내보내집니다. 증거는 원형 보존, 원문 유지(마스킹/비식별화 안 함, 1차 당사자가 공식 기관 검증용으로 제출)이며, 대형 데이터 세트는 통째로 등록할 수 있습니다(첨부 상한 300건/500MB). 같은 파일을 중복 등록하면 중복 제거됩니다.",
		obj(map[string]any{
			"path":       str("현재 실행 디렉터리 기준 경로(예: shots/login-userlist.png). ..로 작업 루트에 돌아갈 수 있지만(예: ../miniapp/<appid>/source/app-service.js) 작업 디렉터리를 벗어나면 안 됩니다"),
			"name":       str("선택: 표시 이름(확장자 포함). 생략하면 파일명 사용"),
			"kind":       str("선택: image|data|log|html|auto(기본은 확장자로 추론)"),
			"source_url": str("선택: 수집 출처 URL"),
			"note":       str("설명: 무엇을 증명하는지(스크린샷은 보고서 그림 설명이 되므로 반드시 구체적으로)"),
			"finding_id": map[string]any{"type": "integer", "description": "선택: 이 증거가 어느 취약점을 증명하는지(report_finding이 반환한 finding_id). 넣으면 그 취약점의 상세 페이지와 단일 취약점 보고서에 이 이미지가 표시됩니다"},
		}, "path"), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Path, Name, Kind, SourceURL, Note string
				FindingID                         int64 `json:"finding_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if t.artifactRecorder == nil {
				return actool.Errorf("증거 첨부 저장소를 쓸 수 없습니다(현재 실행 환경에서 비활성)"), nil
			}
			if t.taskID <= 0 {
				return actool.Errorf("save_evidence에는 작업 컨텍스트가 필요합니다"), nil
			}
			if t.runDir == "" {
				return actool.Errorf("save_evidence에는 현재 실행 디렉터리가 필요합니다(내부 미주입)"), nil
			}
			rec, err := t.artifactRecorder.RecordArtifact(t.taskID, a.FindingID, t.runDir, a.Path, a.Name, a.Kind, a.SourceURL, a.Note)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out, _ := json.Marshal(map[string]any{
				"artifact_id": rec.ID, "name": rec.Name, "kind": rec.Kind,
				"size_bytes": rec.SizeBytes, "note": rec.Note,
			})
			return actool.Text(fmt.Sprintf("evidence saved: artifact %d\n%s\n보고서 작성 시 ![설명](artifact:%d)로 이 이미지를 인용할 수 있습니다.", rec.ID, out, rec.ID)), nil
		})
}

// listArtifacts는 이 작업에 등록된 증거 첨부를 나열한다(worker의 대조, reporter의 인용용).
// reporter에는 작업 컨텍스트가 없으므로 finding_id를 넘겨 도구가 소속 작업을 역조회하게 할 수 있다(v0.4.20).
func (t *ToolSet) listArtifacts() actool.CoreTool {
	return readTool("list_artifacts",
		"이 작업에 등록된 증거 첨부(id/이름/유형/크기/설명/출처)와 할당량(사용/상한)을 나열합니다. save_evidence가 상한에 닿으면 반복 재시도하지 말고, 할당량 상황을 운영자에게 알려 작업 페이지에서 오래된 첨부를 지우거나 시스템 설정의 artifact_max_count를 올리게 하세요. 보고서 작성 시 ![그림 설명](artifact:<id>)로 이미지를 보고서에 넣습니다. reporter는 finding_id를 넘겨 그 취약점이 속한 작업의 첨부를 찾을 수 있습니다.",
		obj(map[string]any{
			"finding_id": map[string]any{"type": "integer", "description": "선택: 현재 취약점 ID. reporter가 소속 작업의 첨부 목록을 찾는 데 씁니다"},
		}), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				FindingID int64 `json:"finding_id"`
			}
			_ = json.Unmarshal(in, &a)
			taskID := t.taskID
			if taskID <= 0 && a.FindingID > 0 && FindingTaskID != nil {
				if tid, err := FindingTaskID(a.FindingID); err == nil && tid != "" {
					if n, err := strconv.ParseInt(tid, 10, 64); err == nil {
						taskID = n
					}
				}
			}
			if ListTaskArtifacts == nil || taskID <= 0 {
				return actool.Text("[]"), nil
			}
			list, err := ListTaskArtifacts(fmt.Sprint(taskID))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			payload := map[string]any{"artifacts": list}
			if TaskArtifactQuota != nil && taskID > 0 {
				qc, qb, qmc, qmb := TaskArtifactQuota(fmt.Sprint(taskID))
				payload["quota"] = map[string]any{"count": qc, "bytes": qb, "max_count": qmc, "max_bytes": qmb}
			}
			out, _ := json.Marshal(payload)
			return actool.Text(string(out)), nil
		})
}
