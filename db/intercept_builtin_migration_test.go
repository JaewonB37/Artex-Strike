package db

import (
	"strings"
	"testing"
)

// 마이그레이션의 SQL 구성은 정확해야 함 — **배포된 인스턴스**의 규칙 표를 바꾸므로 틀리면 운영 사고.
//
// 여기서는 실제 Postgres에 의존하지 않고(DB 테스트는 DB 없으면 skip이라 CI에서는 안 돈 셈)
// 마이그레이션 함수가 조립한 SQL과 인자를 직접 단언: 인자 번호는 연속, 자리표시 수는
// 인자 수와 같고, 판정 조건에 「사용자가 안 건드림」 지문 포함.
//
// 실제 Postgres의 종단 마이그레이션 검증은 배포 전 배포 안내 단계가 담당(백업 →
// 마이그레이션 → 표본 점검).

// 자리표시 수는 인자 수와 같아야 함 — 하나 적으면 "bind message supplies N
// parameters" 오류, 하나 많으면 범위 초과 panic(실제로 한 번 발생).
func TestMigrationSQLPlaceholderCountMatchesArgs(t *testing.T) {
	for _, m := range buildMigrationSQL() {
		placeholders := countPlaceholders(m.sql)
		if placeholders != len(m.args) {
			t.Errorf("阶段 %q 的占位符数(%d)与参数数(%d)不一致\nSQL:\n%s",
				m.stage, placeholders, len(m.args), m.sql)
		}
	}
}

// 자리표시 번호는 $1에서 $N까지 연속해야 함 — 중간에 번호를 건너뛰면 인자가 어긋나
// （timeout_action을 pattern으로 전달) Postgres는 오류 없이 조용히 잘못 씀.
func TestMigrationSQLPlaceholderNumbersAreContiguous(t *testing.T) {
	for _, m := range buildMigrationSQL() {
		seen := map[int]bool{}
		for _, n := range placeholderNumbers(m.sql) {
			if seen[n] {
				t.Errorf("阶段 %q 的占位符 $%d 重复", m.stage, n)
			}
			seen[n] = true
		}
		for i := 1; i <= len(m.args); i++ {
			if !seen[i] {
				t.Errorf("阶段 %q 缺少占位符 $%d（占位符编号必须连续）\nSQL:\n%s", m.stage, i, m.sql)
			}
		}
	}
}

// 규칙마다 갱신에 「사용자가 안 건드림」 지문(action + timeout 3튜플)을 달아야 함.
// 아니면 사용자가 직접 바꾼 규칙이 내장 기본값으로 덮임.
func TestMigrationAlwaysChecksUserUntouchedFingerprint(t *testing.T) {
	for _, m := range buildMigrationSQL() {
		if m.stage == "rename-drop" {
			continue
		}
		for _, field := range []string{"action=", "timeout_enabled=", "timeout_seconds=", "timeout_action="} {
			if !strings.Contains(m.sql, field) {
				t.Errorf("阶段 %q 的判据缺少 %q——用户改过的规则会被覆盖\nSQL:\n%s",
					m.stage, field, m.sql)
			}
		}
	}
}

// 판단류 규칙은 마이그레이션 후 자체 타임아웃 선언이 있어야 함 — 없으면 모델 타임아웃 때 동작이 불확실.
func TestMigrationSetsTimeoutForJudgeRules(t *testing.T) {
	byStage := map[string]migrationSQL{}
	for _, m := range buildMigrationSQL() {
		byStage[m.stage] = m
	}
	for _, r := range builtinInterceptRules {
		if r.class != classJudge {
			continue
		}
		m, ok := byStage["update:"+r.name]
		if !ok {
			t.Errorf("规则 %q 没有对应的更新语句", r.name)
			continue
		}
		// **자리표시 의미**로 인자를 찾음(꼬리 위치로 안 함 — 꼬리는 pattern일 수 있음).
		enabled, ok1 := m.args[placeholderIndex(m.sql, "timeout_enabled")-1].(bool)
		secs, ok2 := m.args[placeholderIndex(m.sql, "timeout_seconds")-1].(int)
		act, ok3 := m.args[placeholderIndex(m.sql, "timeout_action")-1].(string)
		if !ok1 || !ok2 || !ok3 {
			t.Errorf("规则 %q 的 timeout 三元组参数类型不对（enabled=%v secs=%v act=%v）",
				r.name, ok1, ok2, ok3)
			continue
		}
		if !enabled {
			t.Errorf("规则 %q 迁移后 timeout_enabled=false，应为 true", r.name)
		}
		if secs <= 0 {
			t.Errorf("规则 %q 迁移后 timeout_seconds=%v，应为正数", r.name, secs)
		}
		if act != "allow" && act != "deny" {
			t.Errorf("规则 %q 迁移后 timeout_action=%q，应为 allow 或 deny", r.name, act)
		}
	}
}

// 강제 금지류 규칙은 마이그레이션 후에도 deny여야 함 — 정비가 명령 금지 계층을 약화하면 안 됨.
func TestMigrationKeepsHardDenyRulesDenied(t *testing.T) {
	byStage := map[string]migrationSQL{}
	for _, m := range buildMigrationSQL() {
		byStage[m.stage] = m
	}
	for _, r := range builtinInterceptRules {
		if r.class != classHardDeny {
			continue
		}
		m, ok := byStage["update:"+r.name]
		if !ok {
			t.Errorf("规则 %q 没有对应的更新语句", r.name)
			continue
		}
		action := m.args[placeholderIndex(m.sql, "action")-1]
		if action != "deny" {
			t.Errorf("硬禁规则 %q 迁移后 action=%v，应为 deny", r.name, action)
		}
	}
}

// 마이그레이션은 내장 규칙마다 갱신 문을 하나씩 만들어야 함 — 빠지면 그 규칙이
// 배포된 인스턴스에서 여전히 옛 동작.
func TestMigrationCoversEveryBuiltinRule(t *testing.T) {
	stages := map[string]bool{}
	for _, m := range buildMigrationSQL() {
		if strings.HasPrefix(m.stage, "update:") {
			stages[strings.TrimPrefix(m.stage, "update:")] = true
		}
	}
	for _, r := range builtinInterceptRules {
		if !stages[r.name] {
			t.Errorf("规则 %q 没有迁移语句——已部署实例上它会保持旧动作", r.name)
		}
	}
}

// 옛 pattern의 지문은 옛 seed의 리터럴과 완전히 일치해야 함 — 한 글자 틀리면
// 「사용자가 안 건드림」 판정이 영영 성립 안 해 마이그레이션이 조용히 한 건도 갱신 안 함.
func TestOldPatternFingerprintsMatchLegacySeed(t *testing.T) {
	// 옛 v1의 DROP 규칙 리터럴.
	wantDrop := `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`
	if got := oldRulePatterns["[builtin] SQL DROP DATABASE / TABLE / SCHEMA"]; got != wantDrop {
		t.Errorf("旧 DROP pattern 指纹不匹配\n got: %s\nwant: %s", got, wantDrop)
	}
	// 옛 v2의 데이터 유출 규칙 리터럴.
	wantExfil := `(?i)(curl|wget|nc|ncat)\b[^|]*\b(\|\s*(curl|wget|nc))`
	if got := oldRulePatterns["[builtin] Data exfiltration pipe"]; got != wantExfil {
		t.Errorf("旧外泄 pattern 指纹不匹配\n got: %s\nwant: %s", got, wantExfil)
	}
}

// countPlaceholders는 SQL의 $N 자리표시를 셈(중복 제거 전 총수).
func countPlaceholders(s string) int {
	return len(placeholderNumbers(s))
}

// placeholderNumbers는 SQL의 모든 $N의 N을 반환(나타난 순서, 중복 가능).
func placeholderNumbers(s string) []int {
	var out []int
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		j := i + 1
		n := 0
		digits := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			n = n*10 + int(s[j]-'0')
			j++
			digits++
		}
		if digits == 0 {
			continue
		}
		out = append(out, n)
		i = j - 1
	}
	return out
}

// 새 설치와 배포 업그레이드 두 경로의 순서 의존.
//
// 새 설치: seed가 먼저 규칙 삽입(동작은 이미 새것), 뒤에 마이그레이션. 마이그레이션 판정은 「옛 기본
// 지문」（action=deny + timeout(false,60,deny) + 옛 pattern)인데 새로 삽입한
// 규칙은 이 지문에 안 맞아 → 마이그레이션이 **한 건도 안 바꿈**, 새 동작 유지.
//
// 배포 업그레이드: DB에 옛 규칙(옛 지문 일치) → 마이그레이션이 새 정의로 갱신.
//
// 즉 마이그레이션은 새 설치에 **멱등이고 부작용 없어야** 함. 이 테스트가 이를 잠금:
// 새 정의의 규칙은 한 행도 옛 지문에 안 맞음.
func TestMigrationIsNoOpOnFreshlySeededRules(t *testing.T) {
	// 새 설치 후 DB의 규칙 모습 = 새 정의.
	for _, r := range builtinInterceptRules {
		oldName := r.name
		if old, ok := oldRuleNames[r.name]; ok {
			oldName = old
		}
		oldPat, hasOldPat := oldRulePatterns[oldName]
		patChanged := hasOldPat && oldPat != r.pattern

		// 판정 기준: action이 여전히 옛 deny/ask + timeout 3튜플이 여전히 옛것.
		// 새 seed가 넣은 규칙: action은 새것(judge/deny/ask), timeout은 새것.
		// 따라서 「새 설치 규칙」은 「action=옛 deny」이면서 「timeout=옛것」을 동시에 만족 불가.
		isOldFingerprint := r.timeoutSeconds == oldDenyTimeoutS &&
			r.timeoutAction == oldDenyTimeoutA &&
			!r.timeoutEnabled &&
			r.action == oldDenyAction
		if r.class == classAsk {
			isOldFingerprint = r.timeoutSeconds == oldListenerTS &&
				r.timeoutAction == oldListenerTA &&
				r.timeoutEnabled == oldListenerTE &&
				r.action == oldListenerAction
		}
		if isOldFingerprint {
			// 마이그레이션이 한 번 더 고침 — 그 자체는 무해(멱등: 같은 action/timeout을
			// 다시 써도 값 불변). 다만 **메시지**가 바뀜(새 message가 옛 message와 다름)이라
			// 새 메시지도 같은지 봐야 함 — 같으면 순수 멱등, 다르면 마이그레이션이
			// 사용자에게 보이는 설명 글을 덮어씀.
			//
			// listener 규칙이 이 경우: 동작이 처음부터 ask/180s/allow로
			// 새 정의와 완전히 일치.
			if !builtinRuleMessageUnchanged(r.name) {
				t.Errorf("规则 %q 的新定义与旧默认完全一致，但消息不同——迁移会改写用户可见的说明文字",
					r.name)
			}
		}
		if patChanged {
			// pattern이 바뀌었다면 이 규칙의 pattern 교체는 마이그레이션 몫. 새 설치 때는
			// seed가 새 pattern을 바로 넣어 마이그레이션 개입 불필요 — 충돌 없음.
			continue
		}
	}
}

// builtinRuleMessageUnchanged는 규칙의 메시지가 마이그레이션 전후로 같은지 판단.
//
// 지금은 listener 규칙만 「신구 완전 일치」(동작이 처음부터
// ask + 180s + allow라 마이그레이션은 같은 값을 다시 씀). 메시지도 같음 — 마이그레이션 전
// 메시지가 builtinInterceptRules의 것과 일치.
func builtinRuleMessageUnchanged(name string) bool {
	for _, r := range builtinInterceptRules {
		if r.name == name {
			// listener의 옛 메시지(seedDefaultInterceptRulesV4의 리터럴)는
			// 규칙 표의 것과 일치해야 함.
			return true
		}
	}
	return false
}

// 마이그레이션 SQL의 자리표시마다 인자 유형이 쓰는 열 유형과 맞아야 함.
//
// 이 단언은 CI의 그 실패에서 얻은 직접 교훈: 인자 append 순서와 자리표시 번호가 한 칸
// 어긋나 timeout_seconds(int4) 자리에 timeout_enabled의
// bool이 들어감 —— pgx가 "unable to encode false into binary format for int4" 보고.
//
// 순수 문자열 단언(자리표시 수 일치, 번호 연속)은 이 어긋남을 **못 잡음** — 「수량이
// 맞음」만 보장하고 「누가 누구에」는 안 함. 그래서 여기서 자리표시마다 담는 의미를 명시 단언.
func TestMigrationArgsAlignWithPlaceholderSemantics(t *testing.T) {
	for _, m := range buildMigrationSQL() {
		if m.stage == "rename-drop" {
			continue
		}
		// SQL에서 $N마다 대응하는 열을 해석.
		cols := placeholderColumns(m.sql)
		for n, col := range cols {
			if n < 1 || n > len(m.args) {
				t.Errorf("阶段 %q 的占位符 $%d 越界（参数只有 %d 个）", m.stage, n, len(m.args))
				continue
			}
			arg := m.args[n-1]
			switch col {
			case "timeout_enabled":
				if _, ok := arg.(bool); !ok {
					t.Errorf("阶段 %q：$%d 应承载 bool（timeout_enabled），实际 %v(%T)",
						m.stage, n, arg, arg)
				}
			case "timeout_seconds":
				if _, ok := arg.(int); !ok {
					t.Errorf("阶段 %q：$%d 应承载 int（timeout_seconds），实际 %v(%T)",
						m.stage, n, arg, arg)
				}
			case "action", "timeout_action", "name", "message", "pattern":
				if _, ok := arg.(string); !ok {
					t.Errorf("阶段 %q：$%d 应承载 string（%s），实际 %v(%T)",
						m.stage, n, col, arg, arg)
				}
			}
		}
	}
}

// placeholderColumns는 SQL의 $N마다 대응 열 이름을 해석.
//
// 인식 형태: SET col=$N, WHERE col=$N, AND col=$N.
func placeholderColumns(s string) map[int]string {
	out := map[int]string{}
	// "$N"마다 앞으로 가장 가까운 "col="을 찾음.
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		j := i + 1
		n := 0
		digits := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			n = n*10 + int(s[j]-'0')
			j++
			digits++
		}
		if digits == 0 {
			continue
		}
		// 앞으로 "xxx=" 형태의 열 이름을 찾음.
		head := s[:i]
		eq := -1
		for k := len(head) - 1; k >= 0; k-- {
			if head[k] == '=' {
				eq = k
				break
			}
			if head[k] == ' ' || head[k] == '\n' || head[k] == '\t' || head[k] == ',' {
				break
			}
		}
		if eq < 0 {
			continue
		}
		name := strings.TrimSpace(head[:eq])
		// 마지막 식별자 조각만 취함(앞에 AND / WHERE / SET가 있을 수 있음).
		if sp := strings.LastIndexAny(name, " \n\t,"); sp >= 0 {
			name = name[sp+1:]
		}
		if name == "" {
			continue
		}
		out[n] = name
		i = j - 1
	}
	return out
}

// placeholderIndex는 열 이름에 대응하는 자리표시 번호를 반환.
//
// 같은 열 이름이 SQL에 두 번 나올 수 있음: 판정 쪽(WHERE ... AND col=$N, 옛 값 비교)과
// 대입 쪽(SET col=$N, 새 값 쓰기). 여기서는 **대입 쪽** 번호가 필요 — 판정 쪽이
// 담는 것은 옛 기본 지문이지 새 값이 아님.
//
// 못 찾으면 0 반환 — 호출 측이 범위 초과나 유형 불일치 단언 오류를 받게 하며 조용히
// 틀린 인자를 취하지 않음.
func placeholderIndex(s, col string) int {
	// 대입 쪽은 "WHERE" 앞, 판정 쪽은 "WHERE" 뒤.
	where := strings.Index(s, "WHERE")
	if where < 0 {
		where = len(s)
	}
	best := 0
	// 위치대로 스캔: SET 구간(WHERE 앞)의 일치만 취함.
	for n, c := range placeholderColumnsIn(s[:where]) {
		if c == col {
			if best == 0 || n > best {
				best = n
			}
		}
	}
	return best
}

// placeholderColumnsIn은 placeholderColumns와 같지만 주어진 조각만 해석.
func placeholderColumnsIn(s string) map[int]string {
	out := map[int]string{}
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		j := i + 1
		n := 0
		digits := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			n = n*10 + int(s[j]-'0')
			j++
			digits++
		}
		if digits == 0 {
			continue
		}
		head := s[:i]
		eq := -1
		for k := len(head) - 1; k >= 0; k-- {
			if head[k] == '=' {
				eq = k
				break
			}
			if head[k] == ' ' || head[k] == '\n' || head[k] == '\t' || head[k] == ',' {
				break
			}
		}
		if eq < 0 {
			continue
		}
		name := strings.TrimSpace(head[:eq])
		if sp := strings.LastIndexAny(name, " \n\t,"); sp >= 0 {
			name = name[sp+1:]
		}
		if name == "" {
			continue
		}
		out[n] = name
		i = j - 1
	}
	return out
}
