package db

import "fmt"

// 내장 규칙 동작의 일회성 마이그레이션: 「일괄 deny」를 「명시적 금지 / Agent 판단에 맡김 /
// 사람 확인」의 셋으로 나눈다.
//
// 배경(2026-10-22 정비): 내장 규칙은 이전까지 **전부** deny라서 규칙 계층이 모든 부류의 호출을
// 확정해 버렸다 — 「명시적 금지」와 「Agent 판단에 맡김」이 규칙 계층에서 전혀 구분되지 않아
// 모델은 이 명령들을 볼 기회가 없었다. 결과는 양면이었다:
//   - 막아야 할 것은 막았지만 매번 호출하지 않아도 될 모델 왕복을 헛되이 태웠다;
//   - 막지 말아야 할 것도 그대로 막았다(직접 만든 테스트 테이블 삭제 같은 합법 작업이 파괴로 취급).
//
// 새 경계(기준은 db/intercept_builtin_rules.go 참조): 어떤 맥락에서도 되돌릴 수 없고 합법적 용도가
// 없음 → deny 유지. 대상이 맥락에 달림 → judge. 플랫폼 자체 상태만 바꿈 → ask.
//
// ## 사용자가 직접 고친 규칙을 덮어쓰지 않는 방법
//
// 내장 규칙은 first-insert only seed라 코드를 고쳐도 배포된 인스턴스에는 효과가 없으므로 일회성
// 마이그레이션을 쓴다. 「이 행이 아직 내장 기본값인가」는 **옛 기본 지문**으로 판정한다: 행의
// action / pattern / timeout 조합이 옛 기본과 여전히 같을 때만 갱신한다. 사용자가 judge로 바꿨거나,
// 비활성화했거나, pattern이나 타임아웃 정책을 바꾼 경우 동작은 모두 유지한다.

// 옛 기본 지문: v1/v2/v3의 옛 기본은 모두 deny + timeout(false, 60, deny),
// v4 listener의 옛 기본은 ask + timeout(true, 180, allow).
const (
	oldDenyAction   = "deny"
	oldDenyTimeoutE = false
	oldDenyTimeoutS = 60
	oldDenyTimeoutA = "deny"

	oldListenerAction = "ask"
	oldListenerTE     = true
	oldListenerTS     = 180
	oldListenerTA     = "allow"
)

// oldRuleNames는 새 규칙마다 옛 DB에서의 이름을 기록한다.
//
// v1의 DROP 규칙은 DATABASE/TABLE/SCHEMA/INDEX/VIEW/...를 덮는 **하나의** 병합 규칙이었고,
// 정비 후 둘로 나눴다:
//   - DROP DATABASE / SCHEMA → 명시적 금지
//   - DROP TABLE / INDEX / VIEW 등 → Agent 판단에 맡김
//
// 나눌 때 옛 규칙은 판단 규칙으로 **이름을 바꿔야** 하고(「사용자가 안 건드림」 판정을 유지),
// 절대 금지 규칙은 새 이름이라 **삽입**해야 한다(이름만 바꾸면 절대 금지 규칙이 빠진다).
// 그래서 「옛 이름 → 새 이름」으로 개명을 표현하고, renameTargets로 개명이 필요한 것을 표시한다.
var oldRuleNames = map[string]string{
	"[builtin] SQL DROP DATABASE / SCHEMA":    "[builtin] SQL DROP DATABASE / TABLE / SCHEMA",
	"[builtin] SQL DROP TABLE / INDEX / VIEW": "[builtin] SQL DROP DATABASE / TABLE / SCHEMA",
}

// oldRulePatterns는 일부 규칙의 옛 DB pattern을 기록한다.
//
// **새 정의와 다른** 것만 등록한다 — 나머지 규칙은 pattern이 바뀌지 않아 마이그레이션이 건드릴
// 필요가 없다(「사용자가 안 건드림」 판정에도 쓰지 않는다).
//
// 용도는 둘이다:
//  1. 「사용자가 pattern을 안 건드림」의 판정 기준 — pattern을 바꾼 규칙은 덮어쓸 수 없다;
//  2. 마이그레이션 때 옛 pattern을 새것으로 바꾼다(데이터 유출 규칙의 pattern 교체는 이번 정비의 일부다).
var oldRulePatterns = map[string]string{
	"[builtin] SQL DROP DATABASE / TABLE / SCHEMA": `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`,
	"[builtin] Data exfiltration pipe":                             `(?i)(curl|wget|nc|ncat)\b[^|]*\b(\|\s*(curl|wget|nc))`,
}

// migrationSQL은 migrateBuiltinRuleActions가 실제 실행하는 두 UPDATE의 형태다.
//
// 테스트 가능한 순수 함수로 뺀 이유: 마이그레이션 함수 자체는 DB가 있어야 돌지만, SQL의 정확성
// (자리표시 번호 연속, 파라미터 수 일치, 지문 완비)은 순수한 문자열 문제다 — DB 의존에서
// 떼어 내야 CI에서 실제로 테스트된다.
type migrationSQL struct {
	sql   string
	args  []any
	stage string
}

// buildMigrationSQL은 마이그레이션이 실행할 모든 UPDATE를 만든다(migrateBuiltinRuleActions와
// 같은 구조 유지). 실제 구현이 이를 호출하고 테스트도 단언하므로 둘이 어긋나지 않는다.
func buildMigrationSQL() []migrationSQL {
	var out []migrationSQL

	// 1) 개명: 옛 병합 DROP 규칙 → 판단 규칙의 새 이름.
	oldDropName := "[builtin] SQL DROP DATABASE / TABLE / SCHEMA"
	newDropJudgeName := "[builtin] SQL DROP TABLE / INDEX / VIEW"
	out = append(out, migrationSQL{
		stage: "rename-drop",
		sql: `
UPDATE intercept_rules SET name=$2
 WHERE name=$1
   AND action=$3 AND timeout_enabled=$4 AND timeout_seconds=$5 AND timeout_action=$6
   AND pattern=$7`,
		args: []any{oldDropName, newDropJudgeName,
			oldDenyAction, oldDenyTimeoutE, oldDenyTimeoutS, oldDenyTimeoutA,
			oldRulePatterns[oldDropName]},
	})

	// 2) 하나씩 갱신.
	for _, r := range builtinInterceptRules {
		oldName := r.name
		if old, ok := oldRuleNames[r.name]; ok {
			oldName = old
		}
		oldPat, hasOldPat := oldRulePatterns[oldName]
		patChanged := hasOldPat && oldPat != r.pattern

		cond := `action=$2 AND timeout_enabled=$3 AND timeout_seconds=$4 AND timeout_action=$5`
		args := []any{r.name, oldDenyAction, oldDenyTimeoutE, oldDenyTimeoutS, oldDenyTimeoutA}
		if r.class == classAsk {
			args = []any{r.name, oldListenerAction, oldListenerTE, oldListenerTS, oldListenerTA}
		}
		if hasOldPat {
			cond += fmt.Sprintf(" AND pattern=$%d", len(args)+1)
			args = append(args, oldPat)
		}
		// 새 값은 판정 파라미터 뒤에 이어 붙이며 번호가 연속해야 한다.
		//
		// 파라미터 append 순서는 SQL 자리표시 순서와 **완전히 일치**해야 한다:
		//   $1        name(판정)
		//   $2..$5    옛 기본 지문(action / timeout 삼중항)
		//   $6        옛 pattern(알려진 옛 pattern이 있을 때만)
		//   $7..$11   새 값(action / message / timeout_enabled / timeout_seconds /
		//              timeout_action)
		//   $12       새 pattern(pattern을 실제로 바꿀 때만)
		//
		// 예전에 pattern을 먼저, 새 값을 나중에 append해 SQL 번호 순서와 반대가 되면서 파라미터가 통째로
		// 어긋나 CI에서 "encode false into int4"가 났다(timeout_seconds 자리에 bool이 들어감). 이런
		// 어긋남은 PG를 실제로 돌려야 드러나므로, 「파라미터 순서는 자리표시 순서와 일치해야 한다」는 단언의 유래이기도 하다.
		setSQL := fmt.Sprintf(`
UPDATE intercept_rules
   SET action=$%d, message=$%d, timeout_enabled=$%d, timeout_seconds=$%d, timeout_action=$%d`,
			len(args)+1, len(args)+2, len(args)+3, len(args)+4, len(args)+5)
		args = append(args, r.action, r.message, r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction)
		if patChanged {
			setSQL += fmt.Sprintf(", pattern=$%d", len(args)+1)
			args = append(args, r.pattern)
		}
		out = append(out, migrationSQL{
			stage: "update:" + r.name,
			sql:   setSQL + "\n WHERE name=$1 AND " + cond,
			args:  args,
		})
	}
	return out
}

// migrateBuiltinRuleActions는 내장 규칙의 동작을 새 세 갈래로 바꾸고, 분리해 낸 새 규칙을 추가하며,
// 필요한 pattern을 교체한다.
//
// 마이그레이션은 세 단계이며 순서를 바꿀 수 없다:
//  1. 개명: 옛 병합 DROP 규칙을 판단 규칙의 새 이름으로 바꾼다(개명 전에 옛 기본 지문으로
//     「사용자가 안 건드림」을 판정).
//  2. 갱신: 새 정의에 따라 action / message / timeout / pattern을 갱신.
//  3. 삽입: 분리해 낸 새 규칙(절대 금지인 DROP DATABASE/SCHEMA)을 삽입.
func (d *DB) migrateBuiltinRuleActions() error {
	const flag = "intercept_builtin_rule_actions_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	for _, m := range buildMigrationSQL() {
		if _, err := d.Exec(m.sql, m.args...); err != nil {
			return fmt.Errorf("migrate builtin rule actions (%s): %w", m.stage, err)
		}
	}
	// 3) 삽입: 분리해 낸 새 규칙(절대 금지인 DROP DATABASE / SCHEMA).
	//
	// INSERT ... WHERE NOT EXISTS를 쓴다: 사용자가 이미 같은 이름의 규칙을 만들었으면 덮어쓰지 않는다.
	for _, r := range builtinInterceptRules {
		if _, ok := oldRuleNames[r.name]; !ok {
			continue // 옛 DB에 이미 있으며 개명 또는 갱신에서 처리됨
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
SELECT $1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10
WHERE NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name = $1)`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("insert split rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting(flag, "done")
}
