package server

// 응답 문구 지역화 경계(english-full-ui 배치):
//
// writeErr의 msg와 writeJSON 반환 body의 「표시형 필드」 중국어는 프로세스를 떠나기 전에
// 인스턴스 ui_locale에 따라 부분 문자열 수준으로 번역(i18n.LocalizeZh). 덮는 출처는 writeErr 리터럴,
// db/agent 계층의 errors.New/fmt.Errorf에서 올라온 err.Error(), autopilot 이벤트 Summary,
// 알림 제목 — 호출 지점을 하나씩 고칠 필요가 없음.
//
// 설계 경계(반드시 유지):
//   - localizeFields 화이트리스트의 JSON 필드만 번역. name/vuln_class/status 등 편집 가능하거나 필터로
//     되돌아오는 필드는 일부러 제외 — name은 차단 규칙의 마이그레이션 키이고 vuln_class는 프런트엔드가
//     필터 인자로 되돌려 번역하면 데이터와 로직이 깨짐.
//   - 사용자/agent가 만든 중국어 내용(finding 본문, 작업 설명, prompt 텍스트)은 srv.* 수집 목록에 없어
//     자연히 그대로 통과.
//   - localizeMaxBytes보다 큰 응답(transcript/파일 내용/LLM 기록)은 통째로 건너뜀.

import (
	"github.com/chu0119/pojun/i18n"
)

const localizeMaxBytes = 512 * 1024

// localizeFields는 「순수 표시용이며 인자/키로 되돌아오지 않는」 JSON 필드 이름.
// 판정 기준: 편집 가능하되 텍스트로만 저장되는 것(description/message/note/title)은 번역 가능
// (저장되는 것은 동등한 번역문이며 어떤 매칭에도 참여하지 않음). 필터 인자/마이그레이션 키가 되거나
// prompt/본문/파일 내용을 담는 필드는 절대 화이트리스트에 넣지 않는다.
var localizeFields = map[string]bool{
	"error":           true,
	"message":         true,
	"summary":         true,
	"reason":          true,
	"note":            true,
	"title":           true,
	"detail":          true,
	"description":     true,
	"rule_name":       true,
	"decision_reason": true,
	"initial_reason":  true,
	"status_text":     true,
	"purpose":         true,
	"hint":            true,
	"reason_text":     true,
	"text":            true,
	"goal":            true,
	"task_source_summary": true,
	"llm_failover_reason": true,
}

// currentUILocale은 Server 수신자가 없는 writeJSON용: 패키지 수준 원자 캐시를 바로 읽음.
// 로드 전(테스트/초기)에는 ko로 대체(한국어판 포크 기본값).
func currentUILocale() string {
	if v, ok := uiLocaleLoc.Load().(string); ok && v != "" {
		return v
	}
	return "ko"
}

// hasHanFast는 전체 payload를 거칠게 훑음: CJK 바이트가 없으면 unmarshal+순회를 완전히 건너뜀.
// 오판해도 대가 없음 — 다른 CJK가 있으면 LocalizeZh가 모르는 문자열을 그대로 반환.
func hasHanFast(raw []byte) bool {
	for i := 0; i+2 < len(raw); i++ {
		b := raw[i]
		// 一-鿿의 UTF-8 첫 바이트 범위 E4..E9. 걸리면 중국어가 있는 것으로 처리.
		if b >= 0xE4 && b <= 0xE9 && raw[i+1]&0xC0 == 0x80 && raw[i+2]&0xC0 == 0x80 {
			return true
		}
	}
	return false
}

// localizeNode는 해석된 JSON 값을 재귀 순회해 화이트리스트 필드의 문자열을 번역.
func localizeNode(v any, loc string) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if s, ok := x.(string); ok && localizeFields[k] {
				t[k] = i18n.LocalizeZh(loc, s)
				continue
			}
			localizeNode(x, loc)
		}
	case []any:
		for _, x := range t {
			localizeNode(x, loc)
		}
	}
	return v
}
