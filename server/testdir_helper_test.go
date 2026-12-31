package server

// 테스트 기반 시설: 비동기 마무리 경쟁에 관대한 디렉터리.
//
// NewManager/엔진은 비동기 고루틴(activity 쓰기, transcript 저장)을 보유하며 이들은
// m.Close() 이후에도 잠시 살아남아 파일을 쓴다. t.TempDir()의 프레임워크 수준 정리는 엄격한 RemoveAll이므로,
// 이런 "이미 Close했지만 고루틴이 살아 있는" 디렉터리를 만나면 테스트를 바로 FAIL 처리한다
// (unlinkat ... directory is not empty). CI에서 이미 세 차례 재현되었다(서로 다른 테스트명).
//
// testDir은 t.Cleanup 관대한 정리로 대체한다. 비동기 쓰기 고루틴이 종료되길 잠시 기다린 뒤 삭제하고 실패해도 오류를 내지 않는다.
// 문제가 발생했던 테스트만 옮기며, 새 테스트는 기본적으로 계속 t.TempDir()을 사용할 수 있다.

import (
	"os"
	"strings"
	"testing"
	"time"
)

func testDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "artex-strike-test-"+sanitizeName(t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// 30초 백오프 재시도: 비동기 쓰기 고루틴 + 수만 개의 작은 파일이 있는 템플릿 트리는 단일 RemoveAll로 지워지지 않는 경우가 많다.
		var last error
		for i := 0; i < 120; i++ {
			if last = os.RemoveAll(dir); last == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Logf("cleanup temp dir %s: %v", dir, last) // best-effort지만 더 이상 조용히 넘기지 않음
	})
	return dir
}

func sanitizeName(name string) string {
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(name)
}
