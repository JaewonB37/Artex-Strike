package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/JaewonB37/Artex-Strike/db"
)

// rtDB returns the backing DB for Red/Purple Team operational tools (MITRE ATT&CK tags,
// attack path/timeline, credential matrix, RoE policy). Returns nil safely in unit tests
// or shell ToolSets with no database attached.
func (t *ToolSet) rtDB() *db.DB {
	if t.redteamDB != nil {
		return t.redteamDB
	}
	if t.ts != nil {
		return t.ts.DB()
	}
	return nil
}

// SetRedTeamDB injects a DB handle for task-less domain registries (server/assembly.go).
func (t *ToolSet) SetRedTeamDB(d *db.DB) {
	t.redteamDB = d
}

// tagFindingAttack tags a confirmed finding with MITRE ATT&CK technique IDs and
// optional Purple Team detection feedback (alerted/logged/blocked/missed/untested).
func (t *ToolSet) tagFindingAttack() actool.CoreTool {
	return writeTool("tag_finding_attack",
		"확인된 취약점(finding_id)에 MITRE ATT&CK 기법 ID(예: T1190, T1558.003)와 퍼플팀 탐지 상태(alerted|logged|blocked|missed|untested)를 태깅합니다. "+
			"보고서(DOCX/HWPX)와 ATT&CK Navigator JSON 내보내기에 자동 반영됩니다.",
		obj(map[string]any{
			"finding_id": idp("독립 취약점 레코드 ID (report_finding 반환값의 finding_id)"),
			"mitre_techniques": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "MITRE ATT&CK 기법 ID 배열 (예: [\"T1190\", \"T1558.003\"])",
			},
			"detection_status": map[string]any{
				"type":        "string",
				"enum":        []string{"untested", "alerted", "logged", "blocked", "missed"},
				"description": "블루팀(SOC) 탐지 상태: alerted=경보 발생, logged=로그만 기록, blocked=사전 차단, missed=미탐, untested=미확인",
			},
			"detection_notes": str("선택: 관련 로그 소스(Event ID/Sysmon/WAF 등) 또는 탐지·우회 메모"),
		}, "finding_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.rtDB()
			if d == nil {
				return actool.Errorf("데이터베이스 연결이 없어 MITRE ATT&CK 태그를 저장할 수 없습니다."), nil
			}
			var a struct {
				FindingID       json.RawMessage `json:"finding_id"`
				MitreTechniques []string        `json:"mitre_techniques"`
				DetectionStatus string          `json:"detection_status"`
				DetectionNotes  string          `json:"detection_notes"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("입력 인자 파싱 실패: " + err.Error()), nil
			}
			fid := pid(a.FindingID)
			if fid <= 0 {
				return actool.Errorf("유효한 finding_id가 필요합니다."), nil
			}
			if err := d.UpdateFindingRedTeamMeta(fid, a.MitreTechniques, a.DetectionStatus, a.DetectionNotes); err != nil {
				return actool.Errorf("MITRE ATT&CK 태그 저장 실패: " + err.Error()), nil
			}
			norm := db.NormalizeMitreIDs(a.MitreTechniques)
			st := strings.ToLower(strings.TrimSpace(a.DetectionStatus))
			if st == "" {
				st = "untested"
			}
			return jsonResult(map[string]any{
				"ok":               true,
				"finding_id":       fid,
				"mitre_techniques": norm,
				"detection_status": st,
				"detection_notes":  strings.TrimSpace(a.DetectionNotes),
			})
		})
}

// getAttackPath summarizes the current task's end-to-end attack path and timeline.
func (t *ToolSet) getAttackPath() actool.CoreTool {
	return readTool("get_attack_path",
		"현재 작업의 공격 경로 요약(외부 진입 자산 → 검증된 자격 증명 → 핵심 취약점 → MITRE ATT&CK 기법·탐지 집계)과 시간순 타임라인을 조회합니다.",
		obj(map[string]any{
			"task_id": idp("선택: 조회할 작업 ID (생략 시 현재 작업)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.rtDB()
			if d == nil {
				return actool.Errorf("데이터베이스 연결이 없어 공격 경로를 조회할 수 없습니다."), nil
			}
			var a struct {
				TaskID json.RawMessage `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			tid := pid(a.TaskID)
			if tid <= 0 {
				tid = t.taskID
			}
			if tid <= 0 {
				return actool.Errorf("유효한 task_id가 필요합니다."), nil
			}
			summary, err := d.TaskAttackPath(tid)
			if err != nil {
				return actool.Errorf("공격 경로 조회 실패: " + err.Error()), nil
			}
			timeline, _ := d.TaskAttackTimeline(tid)
			return jsonResult(map[string]any{
				"task_id":     tid,
				"attack_path": summary,
				"timeline":    timeline,
			})
		})
}

// credentialVaultList reads masked credential metadata and verified targets for the current task.
func (t *ToolSet) credentialVaultList() actool.CoreTool {
	return readTool("credential_vault_list",
		"현재 작업의 자격 증명 검증 매트릭스를 조회합니다(평문 비밀번호 미노출, 힌트·권한·검증된 대상 호스트만 반환). "+
			"중복 시도 및 AD 계정 잠금을 방지하기 위해 인증 시도 전 먼저 확인하세요.",
		obj(map[string]any{
			"task_id": idp("선택: 조회할 작업 ID (생략 시 현재 작업)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.rtDB()
			if d == nil {
				return actool.Errorf("데이터베이스 연결이 없어 자격 증명 매트릭스를 조회할 수 없습니다."), nil
			}
			var a struct {
				TaskID json.RawMessage `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			tid := pid(a.TaskID)
			if tid <= 0 {
				tid = t.taskID
			}
			if tid <= 0 {
				return actool.Errorf("유효한 task_id가 필요합니다."), nil
			}
			rows, err := d.ListTaskCredentialMatrix(tid)
			if err != nil {
				return actool.Errorf("자격 증명 매트릭스 조회 실패: " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"task_id":     tid,
				"credentials": rows,
			})
		})
}

// credentialVaultRecord records or updates masked credential verification metadata for the current task.
func (t *ToolSet) credentialVaultRecord() actool.CoreTool {
	return writeTool("credential_vault_record",
		"확보·검증된 자격 증명 메타데이터(계정명, 유형, 마스킹 힌트, 권한 수준, 검증 성공 대상 호스트 목록)를 작업 자격 증명 매트릭스에 기록합니다. "+
			"보안상 평문 비밀번호 대신 앞/뒤 일부 등 마스킹된 secret_hint만 저장하세요.",
		obj(map[string]any{
			"task_id":     idp("선택: 작업 ID (생략 시 현재 작업)"),
			"asset_id":    idp("선택: 관련 자산 ID"),
			"kind":        str("유형 (password|ntlm|kerberos|ssh_key|oauth_token|api_key 등)"),
			"username":    str("계정명 또는 식별자 (예: CORP\\svc_sql)"),
			"secret_hint": str("마스킹된 힌트 (평문 비밀번호 입력 금지, 예: S***! 또는 ntlm:a1b2...f9)"),
			"privilege":   str("권한 수준 (예: Domain User, Local Admin, CI Runner)"),
			"verified_targets": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "접근·검증에 성공한 호스트/프로토콜 목록 (예: [\"smb://10.0.0.5\", \"winrm://10.0.0.10\"])",
			},
			"note": str("선택: 출처 또는 참고 메모"),
		}, "username"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.rtDB()
			if d == nil {
				return actool.Errorf("데이터베이스 연결이 없어 자격 증명 매트릭스에 저장할 수 없습니다."), nil
			}
			var a struct {
				TaskID          json.RawMessage `json:"task_id"`
				AssetID         json.RawMessage `json:"asset_id"`
				Kind            string          `json:"kind"`
				Username        string          `json:"username"`
				SecretHint      string          `json:"secret_hint"`
				Privilege       string          `json:"privilege"`
				VerifiedTargets []string        `json:"verified_targets"`
				Note            string          `json:"note"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("입력 인자 파싱 실패: " + err.Error()), nil
			}
			tid := pid(a.TaskID)
			if tid <= 0 {
				tid = t.taskID
			}
			if tid <= 0 {
				return actool.Errorf("유효한 task_id가 필요합니다."), nil
			}
			id, err := d.UpsertTaskCredentialMatrix(tid, pid(a.AssetID), a.Kind, a.Username, a.SecretHint, a.Privilege, a.VerifiedTargets, a.Note)
			if err != nil {
				return actool.Errorf("자격 증명 매트릭스 저장 실패: " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"ok":      true,
				"id":      id,
				"task_id": tid,
				"message": fmt.Sprintf("자격 증명 매트릭스(#%d)에 '%s' 메타데이터가 저장되었습니다.", id, strings.TrimSpace(a.Username)),
			})
		})
}

// getRoEPolicy returns active Rules of Engagement guardrails (operating window & lockout limits).
func (t *ToolSet) getRoEPolicy() actool.CoreTool {
	return readTool("get_roe_policy",
		"현재 적용 중인 교전 규칙(RoE) 가드레일을 조회합니다(허용 시간창, 현재 시각의 허용 여부, 계정당 최대 인증 시도 횟수, 계정 잠금 방지 대기 시간). "+
			"비밀번호 스프레이, 인증 테스트, VDI/AD 점검 전에 반드시 먼저 확인하세요.",
		obj(map[string]any{}),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			d := t.rtDB()
			if d == nil {
				p := db.DefaultRoEPolicy()
				allowed, reason := p.CheckWindow(time.Now())
				return jsonResult(map[string]any{
					"policy":         p,
					"window_allowed": allowed,
					"window_reason":  reason,
				})
			}
			p, err := d.GetRoEPolicy()
			if err != nil {
				return actool.Errorf("RoE 정책 조회 실패: " + err.Error()), nil
			}
			allowed, reason := p.CheckWindow(time.Now())
			return jsonResult(map[string]any{
				"policy":         p,
				"window_allowed": allowed,
				"window_reason":  reason,
			})
		})
}
