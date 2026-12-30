package agent

// Payload Lab 도구: 템플릿/인코딩/해시/자체 점검. 생성물은 작업/플랫폼 디렉터리에만 저장하고
// 실행하거나 자동으로 투입하지 않는다. 대상에 쓸지는 이후 WebShell/C2 등 실행류 도구가 정한다.
// 자체 점검 게이트: 플랫폼 식별자/개인 키 등 high급 발견이 있는 생성물은 디스크 저장을 거부한다.

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/payload"
)

type PayloadLabStore interface {
	PayloadBuild(ctx context.Context, taskID int64, in payload.BuildInput) (map[string]any, error)
	PayloadBuilds(ctx context.Context, taskID int64) ([]db.PayloadBuild, error)
}

var payloadLab PayloadLabStore

func SetPayloadLabStore(s PayloadLabStore) { payloadLab = s }

func (t *ToolSet) payloadList() actool.CoreTool {
	return readTool("payload_list",
		"Payload Lab의 사용 가능한 템플릿과 최근 빌드 이력을 나열합니다(템플릿 id/언어/파라미터; 이력에 sha256/경로/자체 점검 요약 포함).",
		obj(map[string]any{"history_limit": intp("이력 개수, 기본 20")}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if payloadLab == nil {
				return actool.Errorf("Payload Lab 비활성"), nil
			}
			var a struct {
				Limit int `json:"history_limit"`
			}
			_ = json.Unmarshal(in, &a)
			rows, err := payloadLab.PayloadBuilds(ctx, t.taskID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			limit := a.Limit
			if limit <= 0 || limit > 100 {
				limit = 20
			}
			if len(rows) > limit {
				rows = rows[:limit]
			}
			return jsonResult(map[string]any{"templates": payload.Templates(), "builds": rows})
		})
}

func (t *ToolSet) payloadGenerate() actool.CoreTool {
	return writeTool("payload_generate",
		"템플릿에 따라 인코딩/해시/정적 자체 점검을 거친 페이로드 파일을 생성합니다(실행하지 않고 전달하지 않음). 템플릿/파라미터는 먼저 payload_list로 확인하세요. 자체 점검을 통과하지 못하면 저장을 거부합니다.",
		obj(map[string]any{
			"template": str("템플릿 id, 예: php-eval / ps1-iex"),
			"params":   map[string]any{"type": "object", "description": "템플릿 파라미터, 예: {\"param\":\"c\"} 또는 {\"url\":\"https://...\"}"},
			"encoders": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "선택적 단일 계층 인코딩: base64 / hex / xor:<key>"},
			"task_id":  idp("선택: 작업 연결(기본 현재 작업)"),
		}, "template"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if payloadLab == nil {
				return actool.Errorf("Payload Lab 비활성"), nil
			}
			var a struct {
				Template string            `json:"template"`
				Params   map[string]string `json:"params"`
				Encoders []string          `json:"encoders"`
				TaskID   json.RawMessage   `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			taskID := t.taskID
			if id := pid(a.TaskID); id > 0 {
				taskID = id
			}
			out, err := payloadLab.PayloadBuild(ctx, taskID, payload.BuildInput{
				Template: a.Template, Params: a.Params, Encoders: a.Encoders,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) payloadScan() actool.CoreTool {
	return readTool("payload_scan",
		"페이로드 파일(작업 디렉터리 내 상대 경로) 또는 직접 준 소스에 대해 로컬 정적 자체 점검을 합니다: 플랫폼 식별자/개인 키/하드코딩 자격 증명/실행 면. AV 판정이 아닙니다.",
		obj(map[string]any{
			"path":   str("작업 디렉터리 내 상대 경로(source와 둘 중 하나)"),
			"source": str("소스 텍스트 직접 제공(path와 둘 중 하나)"),
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Path   string `json:"path"`
				Source string `json:"source"`
			}
			_ = json.Unmarshal(in, &a)
			src := a.Source
			if strings.TrimSpace(a.Path) != "" {
				p, err := t.codeAuditResolve(a.Path)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				raw, err := os.ReadFile(p)
				if err != nil {
					return actool.Errorf("파일 읽기 실패: " + err.Error()), nil
				}
				if len(raw) > 2<<20 {
					return actool.Errorf("파일이 2MB를 넘어 정적 스캔을 거부합니다"), nil
				}
				src = string(raw)
			}
			if strings.TrimSpace(src) == "" {
				return actool.Errorf("path와 source 중 최소 하나를 주세요"), nil
			}
			return jsonResult(payload.Scan(src))
		})
}

func (t *ToolSet) PayloadLabTools() []actool.CoreTool {
	return []actool.CoreTool{t.payloadList(), t.payloadGenerate(), t.payloadScan()}
}
