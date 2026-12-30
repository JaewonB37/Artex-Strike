package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

// miniapp_audit(v0.4.99): 위챗 미니프로그램 언패킹 산출물 정적 감사.
//
// js_audit과 같은 내장 Python 스크립트(js_audit.py의 --dir 분기)를 공유하며
// 스캔 규칙을 복제하지 않는다. 도구 자체는 경로 검증과 명령 조립만 하고 실제 스캔은 Bash에 맡긴다.
// 이렇게 하면 js_audit의 DB schema를 바꾸지 않으면서(기존 DB의 required는 자동으로 풀리지 않음)
// worker/pentest가 “미니프로그램 디렉터리 감사”라는 진입점을 바로 볼 수 있다.
func (t *ToolSet) miniappAudit() actool.CoreTool {
	return readTool(
		"miniapp_audit",
		"위챗 미니 프로그램 언패킹 산출물 정적 감사(순수 로컬, 요청을 보내지 않음; OSV 의존성 조회 제외):"+
			"인터페이스/도메인, 하드코딩된 키(AppSecret/AK/SK/JWT/AES/지도 key), 클라우드 개발 env/클라우드 함수/컬렉션,"+
			"서명 후보, 페이지 라우트, sourceMap과 의존성 취약점을 스캔합니다. 입력은 언패킹 디렉터리(보통 <taskRoot>/miniapp/<appid>/source)."+
			"명령 하나를 반환하니 Bash에 넘겨 실행하세요. report.json / endpoints.txt / secrets.txt(키 마스킹)를 출력합니다.",
		obj(map[string]any{
			"dir":   str("언패킹 산출물 디렉터리: 이번 run 디렉터리 기준 상대 경로 또는 작업 루트 안의 절대 경로(보통 <taskRoot>/miniapp/<appid>/source)"),
			"appid": str("미니 프로그램 AppID(선택, 보고서 표기용일 뿐; 위챗 계정 wxid는 넘기지 마세요)"),
			"osv":   map[string]any{"type": "boolean", "description": "OSV 의존성 취약점 조회 여부(기본 true)"},
		}, "dir"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Dir   string `json:"dir"`
				AppID string `json:"appid"`
				OSV   *bool  `json:"osv"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패: " + err.Error()), nil
			}
			dir := strings.TrimSpace(a.Dir)
			if dir == "" {
				return actool.Errorf("dir은 비어 있을 수 없습니다"), nil
			}
			if strings.TrimSpace(t.runDir) == "" {
				return actool.Errorf("miniapp_audit 비활성: 이번 run에 사용할 수 있는 작업 디렉터리가 없습니다"), nil
			}
			runDir := t.runDir
			taskRoot := runDir
			// worker의 runDir은 tasks/<id>/i<N> 형태이고, 작업 루트는 그 부모 디렉터리다.
			if ok, _ := regexp.MatchString(`^i[0-9]+$`, filepath.Base(runDir)); ok {
				taskRoot = filepath.Dir(runDir)
			}
			abs := dir
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(runDir, abs)
			}
			abs = filepath.Clean(abs)
			if resolved, err := filepath.EvalSymlinks(abs); err == nil {
				abs = resolved
			}
			if resolved, err := filepath.EvalSymlinks(taskRoot); err == nil {
				taskRoot = resolved
			}
			rel, err := filepath.Rel(taskRoot, abs)
			if err != nil || strings.HasPrefix(rel, "..") {
				return actool.Errorf(fmt.Sprintf("dir이 작업 디렉터리 범위를 벗어났습니다: %s", a.Dir)), nil
			}
			info, err := os.Stat(abs)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("디렉터리가 없거나 읽을 수 없습니다: %v", err)), nil
			}
			if !info.IsDir() {
				return actool.Errorf(fmt.Sprintf("dir이 디렉터리가 아닙니다: %s", a.Dir)), nil
			}
			script := t.ensureJsAuditScript()
			if script == "" {
				return actool.Errorf("miniapp_audit 비활성: 스크립트 저장 실패"), nil
			}
			out := filepath.Join(runDir, "miniapp-audit")
			cmd := fmt.Sprintf("python3 %s --dir %s --out %s", script, quoteShell(abs), quoteShell(out))
			if appid := strings.TrimSpace(a.AppID); appid != "" {
				cmd += " --appid " + quoteShell(appid)
			}
			if a.OSV != nil && !*a.OSV {
				cmd += " --no-osv"
			}
			return jsonResult(map[string]any{
				"run_with_bash": cmd,
				"dir":           abs,
				"out":           out,
				"note": "순수 로컬 스캔입니다. report.json에 routes/endpoints/secrets/cloud/sign_candidates/summary가 들어 있습니다." +
					"키는 먼저 record_fact로 유효성을 검증하고, 인터페이스는 insert_assets(type=endpoint)로 일괄 등록하며," +
					"클라우드 환경/함수는 mini-program skill의 references/04에 따라 계속하세요.",
			})
		})
}
