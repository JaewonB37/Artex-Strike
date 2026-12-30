package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"
)

// smokeEnv는 스모크 테스트가 띄운 자식 프로세스가 Bootstrap을 바로 건너뛰게 한다.
//
// 엄밀히는 안 붙여도 문제없다: 자식의 os.Executable()이 pojun.new라 유도되는 모든 경로에 .new 접두가
// 붙어 실제 업그레이드 파일에 닿지 않는다. 하지만 이런 우연에 기대는 것은 취약하니, 명시적 단락이
// 한눈에 알기 쉽고 자식의 불필요한 디스크 탐지도 줄인다.
const smokeEnv = "POJUN_SELFUPDATE_SMOKE"

// Action은 Bootstrap이 main에 주는 지시.
type Action int

const (
	// Continue: 평소대로 server 시작.
	Continue Action = iota
	// Restart: ExitRestart로 즉시 종료해 감시 스크립트가 다시 띄우게 한다.
	Restart
)

// State는 이번 기동의 업그레이드 상태를 설명해 /api/update/check가 프런트엔드에
// 「지난 업그레이드가 성공했는지 롤백됐는지」를 사실대로 알려주게 한다.
type State struct {
	Pending     bool   // 교체 뒤 아직 안정 확인 전
	RolledBack  bool   // 이번 기동에서 방금 자동 롤백을 실행함
	FailedStage bool   // 임시 파일 검증/스모크 실패로 폐기함
	Detail      string // 사용자용 한 줄 설명
}

// Bootstrap은 main의 가장 처음에 실행되며 포트 수신이나 DB 열기 전에 호출해야 한다.
//
// 세 가지 상황:
//
//	① 임시 파일 pojun.new 있음  → 검증 + 스모크, 통과하면 교체하고 재시작 요청. 실패하면 버리고 옛 버전 계속 실행
//	② 표시 파일만 남음          → 방금 교체 직후라는 뜻이며 시도 횟수를 누적, 연속 실패가 많으면 롤백
//	③ 아무것도 없음            → 정상 기동
func Bootstrap() (Action, State) {
	if os.Getenv(smokeEnv) != "" {
		return Continue, State{}
	}
	p, err := ResolvePaths()
	if err != nil {
		log.Printf("[update] 부트스트랩 건너뜀: %v", err)
		return Continue, State{}
	}

	if _, err := os.Stat(p.New); err == nil {
		return applyStaged(p)
	}

	m, ok := readMarker(p.Marker)
	if !ok {
		return Continue, State{}
	}
	return confirmOrRollback(p, m)
}

// applyStaged는 「임시 파일 있음」을 처리한다: 검증 통과면 교체, 실패면 폐기.
//
// 업그레이드 경로에서 실행 파일을 덮어쓰는 유일한 곳이자 마지막 관문 — 스모크 테스트가 다운로드 손상,
// 아키텍처 선택 오류, 동적 링크 누락 같은 문제를 걸러낸다. 실행 못 하는 바이너리를 통과시키면
// 감시 스크립트가 지치지 않고 계속 띄우는데 Go 코드는 실행될 기회가 없어 자동 롤백도 불가능하다.
func applyStaged(p Paths) (Action, State) {
	m, _ := readMarker(p.Marker)

	if err := verifyStaged(p); err != nil {
		log.Printf("[update] 준비된 새 버전이 검증을 통과하지 못해 폐기함, 현재 버전으로 계속 실행: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "새 버전 검증 실패, 폐기함: " + err.Error()}
	}

	if err := swap(p); err != nil {
		log.Printf("[update] 교체 실패, 현재 버전으로 계속 실행: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "교체 실패: " + err.Error()}
	}

	// 교체 성공. 표시를 남겨 다음 기동(새 버전이 돎)이 안정 여부를 확인하게 한다.
	m.Attempts = 0
	if m.StagedAt == 0 {
		m.StagedAt = time.Now().Unix()
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] 업그레이드 마커 쓰기 실패(자동 롤백 능력 상실): %v", err)
	}
	log.Printf("[update] %s(으)로 교체함, 재시작을 위해 종료(exit %d)", orUnknown(m.To), ExitRestart)
	return Restart, State{Pending: true}
}

// confirmOrRollback은 「교체 뒤 기동」을 처리한다: 시도 횟수를 누적하고 초과하면 옛 버전으로 되돌린다.
//
// 카운트는 Go 코드가 실행된 뒤에만 늘어나므로 「실행은 되는데 초기화에서 크래시」(설정 비호환,
// 포트 점유, DB 마이그레이션 폭발 등) 류를 덮는다. 「exec 자체가 불가」는 교체 전 스모크 테스트가
// 막으며, 둘을 합쳐야 완전하다.
func confirmOrRollback(p Paths, m marker) (Action, State) {
	m.Attempts++
	if m.Attempts > maxAttempts {
		if err := rollback(p); err != nil {
			// 롤백까지 실패했으면 더 재시작하지 않는다. 아니면 무한 재시작에 빠진다. 표시를 지우고 현재 상태로
			// 기동하게 둔다 — 못 뜨면 적어도 사용자가 로그에서 원인을 볼 수 있다.
			log.Printf("[update] 새 버전이 연속 %d회 시작 실패, 롤백도 실패: %v", maxAttempts, err)
			_ = os.Remove(p.Marker)
			return Continue, State{Detail: "새 버전 시작 실패 및 롤백 실패: " + err.Error()}
		}
		log.Printf("[update] 새 버전이 연속 %d회 시작 실패, %s(으)로 롤백함, 재시작을 위해 종료(exit %d)",
			maxAttempts, orUnknown(m.From), ExitRestart)
		_ = os.Remove(p.Marker)
		return Restart, State{RolledBack: true, Detail: fmt.Sprintf("새 버전 시작 실패, %s(으)로 롤백함", orUnknown(m.From))}
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] 업그레이드 마커 업데이트 실패: %v", err)
	}
	log.Printf("[update] 새 버전 시작 중(%d/%d번째 시도), 안정 실행되면 업그레이드를 확정함",
		m.Attempts, maxAttempts)
	return Continue, State{Pending: true}
}

// Settle은 새 버전이 안정적으로 실행됨을 확인하고 업그레이드 표시를 지운다.
//
// main이 HTTP 수신을 시작한 뒤 지연 호출한다: 이 시간을 살아남아야 인정하며, 아니면 표시가 남아
// 다음 기동에서 시도 횟수를 계속 누적해 롤백이 트리거될 때까지 간다.
func Settle() {
	p, err := ResolvePaths()
	if err != nil {
		return
	}
	settle(p)
}

func settle(p Paths) {
	if _, ok := readMarker(p.Marker); !ok {
		return // 업그레이드 뒤 기동이 아니면 할 일 없음
	}
	if err := os.Remove(p.Marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[update] 업그레이드 마커 제거 실패: %v", err)
		return
	}
	log.Printf("[update] 새 버전이 안정적으로 실행됨, 업그레이드 완료(이전 버전은 %s(으)로 보존)", p.Old)
}

// SettleDelay는 「새 버전이 살아남았다」고 판정하는 데 필요한 실행 시간.
const SettleDelay = 30 * time.Second

// verifyStaged는 임시 파일 검증: 먼저 SHA256 비교, 그다음 실제로 한 번 띄운다.
func verifyStaged(p Paths) error {
	want, err := os.ReadFile(p.Sum)
	if err != nil {
		return fmt.Errorf("체크섬 읽기: %w", err)
	}
	got, err := fileSHA256(p.New)
	if err != nil {
		return fmt.Errorf("체크섬 계산: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(string(want)), got) {
		return errors.New("SHA256 불일치(다운로드 손상 또는 변조됨)")
	}
	return smokeTest(p.New)
}

// smokeTest는 -h로 새 바이너리를 띄워 현재 시스템에서 정말 실행되는지 확인.
// 다운로드 잘림, 아키텍처 선택 오류(exec format error), 의존성 누락 같은 문제를 크게 거른다.
func smokeTest(bin string) error {
	return smokeTestWithArgs(bin, []string{"-h"})
}

// swap은 현재 바이너리를 임시 새 버전으로 바꾼다.
//
// Unix와 Windows 모두 실행 중인 실행 파일의 rename을 허용한다(Windows가 금지하는 것은 삭제와 덮어쓰기이며
// rename은 해당 없음). 그래서 플랫폼 분기가 필요 없고 먼저 스스로를 멈출 필요도 없다.
func swap(p Paths) error {
	// Windows의 rename은 기존 대상을 덮지 않으므로 지난 업그레이드가 남긴 .old를 먼저 지워야 한다.
	if err := os.Remove(p.Old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("이전 백업 %s 정리: %w", p.Old, err)
	}
	if err := os.Rename(p.Current, p.Old); err != nil {
		return fmt.Errorf("현재 버전 백업: %w", err)
	}
	if err := os.Rename(p.New, p.Current); err != nil {
		// 교체는 실패했는데 현재 버전은 이미 옮겨졌다면 원래대로 돌려놔야 한다. 아니면 다음 기동에 실행 파일이 없다.
		if rerr := os.Rename(p.Old, p.Current); rerr != nil {
			return fmt.Errorf("새 버전 설치 실패(%v), 현재 버전 복구도 실패: %w", err, rerr)
		}
		return fmt.Errorf("새 버전 설치: %w", err)
	}
	_ = os.Remove(p.Sum)
	return nil
}

// rollback은 swap이 백업한 옛 버전을 되돌린다.
func rollback(p Paths) error {
	if _, err := os.Stat(p.Old); err != nil {
		return fmt.Errorf("롤백할 백업 %s이(가) 없음: %w", p.Old, err)
	}
	// 못 뜨는 새 버전은 지우지 않고 .failed로 옮겨 조사용으로 남긴다.
	failed := p.Current + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(p.Current, failed); err != nil {
		return fmt.Errorf("실패한 버전 이동: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		return fmt.Errorf("이전 버전 복구: %w", err)
	}
	return nil
}

// Rollback은 /api/update/rollback의 구현: 이전 버전으로 능동 복귀.
// 교체만 하며 재시작은 마찬가지로 감시 스크립트에 맡긴다(호출 측이 이어서 ExitRestart로 종료).
func Rollback() error {
	p, err := ResolvePaths()
	if err != nil {
		return err
	}
	if _, err := os.Stat(p.Old); err != nil {
		return errors.New("롤백할 이전 버전이 없음(" + p.Old + " 없음)")
	}
	cleanStaged(p)
	if err := smokeTest(p.Old); err != nil {
		return fmt.Errorf("이전 버전을 실행할 수 없어 롤백을 거부함: %w", err)
	}
	// 현재와 백업을 교환: 롤백한 뒤 다시 되돌릴 수 있다.
	tmp := p.Current + ".swap"
	_ = os.Remove(tmp)
	if err := os.Rename(p.Current, tmp); err != nil {
		return fmt.Errorf("현재 버전 이동: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		_ = os.Rename(tmp, p.Current)
		return fmt.Errorf("이전 버전 설치: %w", err)
	}
	if err := os.Rename(tmp, p.Old); err != nil {
		log.Printf("[update] 롤백 후 백업 정리 실패(실행에 영향 없음): %v", err)
	}
	_ = os.Remove(p.Marker)
	return nil
}

// HasBackup은 롤백할 이전 버전이 있는지 알려주며 프런트엔드가 롤백 버튼을 보일지 결정.
func HasBackup() bool {
	p, err := ResolvePaths()
	if err != nil {
		return false
	}
	_, err = os.Stat(p.Old)
	return err == nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "알 수 없는 버전"
	}
	return s
}
