package server

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// autopilot 목표 리필(v0.6.7).
//
// 현장 문제(2026-11-07 작업 #5): 목표 8개를 planner가 하나씩 prove_goal한 뒤 goal_met이 settle을
// 발동해 작업이 2시간 만에 done — 범위 안 자산 47개가 미테스트이고 high 취약점 4개는 「존재 확인」만
// 하고 데이터 확보/영향 증명이 없었다. 자율 추진의 본뜻은 「더 칠 게 없을 때까지」이지
// 「이 고정 목표를 다 치면 끝」이 아니다.
//
// 리필 규칙(모두 만족해야 리필):
//  1. 작업의 autopilot이 켜져 있고 `autopilot_extend_waves`(기본 3, 0=끔)를 다 안 씀
//  2. deadline 전(5분 여유)
//  3. 실제 할 일이 있음: 범위 안 미테스트 자산이 있거나 high/critical 취약점이 등록됨
//
// 리필 동작: 다음 층 목표 1–2개를 자동 추가(미테스트 자산 커버 / 고위험 악용 체인과 영향 증명),
// 작업 루트 아래에 걸고 planner를 깨움. 이번에는 실행 중 worker를 취소하지 않고 settle하지 않음.
const (
	settingAutopilotExtendWaves  = "autopilot_extend_waves"
	defaultAutopilotExtendWaves  = 10
	autopilotExtendDeadlineGrace = 5 * time.Minute
)

func (e *Engine) maybeExtendAutopilot(t *Task) bool {
	if t == nil || !t.AutopilotEnabled() || e.m.pg == nil {
		return false
	}
	pg := e.m.pg
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	waves, ok := settingInt(pg, settingAutopilotExtendWaves)
	if !ok {
		waves = defaultAutopilotExtendWaves
	}
	if waves <= 0 || waves > 10 {
		if waves <= 0 {
			return false
		}
		waves = 10
	}
	waveKey := fmt.Sprintf("autopilot_wave_%d", taskID)
	used, _ := settingInt(pg, waveKey)
	if used >= waves {
		return false
	}
	if dl := t.lifecycleSnapshot().DeadlineAt; dl > 0 && time.Now().Add(autopilotExtendDeadlineGrace).Unix() >= dl {
		return false
	}

	untested := 0
	var matrix *agent.CoverageMatrix
	if e.m.assets != nil {
		matrix = agent.CoverageMatrixForTask(e.m.assets, t.Store, taskID)
		if matrix != nil {
			untested = matrix.UntestedAssets
		} else if _, total, err := e.m.assets.ListUntestedAssetsWithSources(taskID, "", 1, 0); err == nil {
			untested = total
		}
	}
	var highFindings int
	_ = pg.QueryRow(`SELECT count(*) FROM findings WHERE task_id=$1 AND severity IN ('critical','high')`, taskID).Scan(&highFindings)
	if untested == 0 && highFindings == 0 {
		return false
	}

	// 진전 게이트: 지난 리필 뒤 새 fact/finding이 없으면 「리필해도 산출 없음」이므로 더 리필하지 않음 —
	// 이것이 「목적 달성까지 멈추지 않음」과 「무한 헛돌기」의 경계(사용자는 예산 없음도, 제자리걸음 없음도 원함).
	var facts, findings int
	_ = pg.QueryRow(`SELECT
	  (SELECT count(*) FROM exploration_nodes WHERE kind='fact' AND exploration_id=(SELECT exploration_id FROM tasks WHERE id=$1)),
	  (SELECT count(*) FROM findings WHERE task_id=$1)`, taskID).Scan(&facts, &findings)
	markKey := fmt.Sprintf("autopilot_ext_mark_%d", taskID)
	mark := fmt.Sprintf("f%d|n%d", facts, findings)
	// 진전 게이트는 「미테스트 자산이 없을」 때만 적용: 범위에 미테스트 자산이 있으면 「할 일이 조금 남음」 —
	// 사용자 요구는 계속하기(지난 파도에 산출이 없었어도 방법이 틀렸다는 뜻이라 방법을 바꿔야지 끝내면 안 됨).
	// 고위험 취약점 자체는 시간이 지나도 사라지지 않으므로 그것만으로 리필하지 않는다.
	if used > 0 && untested == 0 {
		if prev, ok, _ := pg.GetSetting(markKey); ok && prev == mark {
			return false
		}
	}
	_ = pg.SetSetting(markKey, mark)

	// 리필 계단: 리필마다 한 층 전진해, 같은 「고위험 악용 체인」 목표를 반복해 더했다가 또 완료 판정되는 것을 피함.
	ladder := []string{
		"이미 등록된 고위험/치명 취약점의 익스플로잇 체인과 영향 면을 증명 완료: 비즈니스를 파괴하지 않는 전제에서 데이터 수집/권한 상승/횡적 도달성 검증을 하고, 항목마다 영향 증명(요청-응답 또는 명령 출력 + 영향 설명)을 보충",
		"이미 뚫은 데이터 면을 최대로 확장: 도달 가능이 증명된 인터페이스에 대해 페이지/시간대/내보내기로 전체 증거 수집(읽기 전용, 속도 제한, 배치별 저장 및 해시 등록)",
		"동족 확산: 검증된 메커니즘을 같은 클러스터/같은 프레임워크/같은 배치의 다른 자산(같은 C 대역, 같은 배포 도메인, 같은 백엔드 템플릿)에 적용해 항목별로 검증하고 보고서 작성",
		"미커버 면 0으로: 범위 안에서 아직 테스트하지 않은 자산을 취약점 매트릭스에 따라 유형별로 보충 테스트(미인증/권한 우회/SQLi/XSS/SSRF/업로드/명령 실행/약한 비밀번호/CVE/로직)",
		"이미 확인된 입구의 다음 계층 심층 공략: 현재 권한/자격 증명에서 출발해 횡적 이동, 지속성 도달성, 더 높은 가치의 데이터를 시도(승인 경계 안, 읽기 우선)",
	}
	stage := ladder[len(ladder)-1]
	if used < len(ladder) {
		stage = ladder[used]
	}
	// v0.4.100: 「미커버 면 0」 파도까지 리필할 때, 커버리지 매트릭스로 가장 보충할 칸을 지목하며
	// 판에 박힌 한마디만 주지 않는다.
	if used == 3 && matrix != nil && len(matrix.TopGaps) > 0 {
		g := matrix.TopGaps[0]
		samples := strings.Join(g.Samples, "、")
		if samples == "" {
			samples = "list_untested_assets 참고"
		}
		stage = fmt.Sprintf("미커버 면 0으로: %s 유형 자산의 【%s】을(를) 우선 보충(%d개 미테스트, 샘플: %s); 해당 공략으로 자산별 검증하고, 맞지 않으면 fact로 설명하세요.",
			g.AssetType, agent.DimensionLabel(g.Dimension), g.Untested, samples)
	}
	txt := fmt.Sprintf("%s(리필 %d번째 파도: 등록된 고위험 %d건, 미테스트 자산 %d개)", stage, used+1, highFindings, untested)
	texts := []string{txt}

	of, _ := t.Store.OriginFactID()
	added := 0
	for _, txt := range texts {
		id, err := t.Store.AddGoal(map[string]any{"text": txt}, "autopilot")
		if err != nil {
			log.Printf("[autopilot] task %d 리필 목표 쓰기 실패: %v", taskID, err)
			continue
		}
		if of > 0 && id > 0 {
			_ = t.Store.Link(of, db.RelSpawns, id)
		}
		added++
	}
	if added == 0 {
		return false
	}
	_ = pg.SetSetting(waveKey, fmt.Sprintf("%d", used+1))
	_ = pg.InsertAutopilotEvent(t.ID, "extend_goals",
		fmt.Sprintf("목표 달성 후 리필 %d/%d번째 파도: 미테스트 자산 %d, 고위험 취약점 %d, 다음 계층 목표 %d건 추가",
			used+1, waves, untested, highFindings, added))
	t.NotifyGoal(texts)
	log.Printf("[autopilot] task %d 목표 달성 → 리필 %d/%d번째 파도(미테스트 자산 %d, 고위험 %d, 신규 목표 %d건)",
		taskID, used+1, waves, untested, highFindings, added)
	return true
}

// autopilotRelentlessFromPG는 「목적 달성까지 멈추지 않음」 스위치를 읽음(기본 켬).
// 켬: worker에 라운드당 벽시계 예산 없음, 증가 없음 마무리 안 걸고 의도 token 예산 알림 주입 안 함.
// autopilot의 auto_rounds 마무리도 억제하며 goal_met 때 할 일이 있으면 자동 리필.
func autopilotRelentlessFromPG(pg interface {
	GetSetting(string) (string, bool, error)
}) bool {
	if pg == nil {
		return true
	}
	v, ok, err := pg.GetSetting("autopilot_relentless")
	if err != nil || !ok {
		return true
	}
	return v != "false" && v != "0"
}

// autopilotIntentMaxHoursFromPG는 의도 하나의 대비 벽시계를 읽음(시간, 기본 0=무제한).
// relentless는 모든 「진전 없음」 게이트를 없앴다. 시간 제한이 필요한 작업은 설정에서 명시.
func autopilotIntentMaxHoursFromPG(pg interface {
	GetSetting(string) (string, bool, error)
}) int {
	if pg == nil {
		return 0
	}
	v, ok, err := pg.GetSetting("autopilot_intent_max_hours")
	if err != nil || !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 0
	}
	if n > 24 {
		return 24
	}
	return n
}

// autopilotExtendWavesFromPG는 리필 파도 상한을 읽음(기본 10, 0=끔).
func autopilotExtendWavesFromPG(pg *db.DB) int {
	if n, ok := settingInt(pg, settingAutopilotExtendWaves); ok {
		if n < 0 {
			return 0
		}
		if n > 10 {
			return 10
		}
		return n
	}
	return defaultAutopilotExtendWaves
}

// autopilotExtendWave는 현재까지 쓴 파도 수를 읽음(관리 면/디버그용).
func (e *Engine) autopilotExtendWave(taskID int64) int {
	n, _ := settingInt(e.m.pg, fmt.Sprintf("autopilot_wave_%d", taskID))
	return n
}
