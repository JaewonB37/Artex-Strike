package server

// Windows 친화적인 테스트 임시 디렉터리.
//
// t.TempDir()의 정리는 동기 os.RemoveAll이다. 백그라운드 쓰기 고루틴(SQLite WAL 플러시, mitmproxy
// 마무리, 아카이브 고루틴)이 열거와 삭제 사이에 디렉터리를 건드리기만 해도 Windows는
// "The directory is not empty" 오류를 내며 테스트 전체를 실패 처리한다(단언은 이미 통과했음에도).
//
// tempDir은 정리 시 백오프 재시도를 수행한다. 대부분 50–200ms 안에 핸들이 해제되며, 끝까지 재시도해도
// 실패하면 t.Errorf를 호출한다(오류를 삼키지 않으므로 실제 누수는 여전히 실패한다).

import (
	"os"
	"testing"
	"time"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "artex-strike-test-")
	if err != nil {
		t.Fatalf("create temp dir: %v", err)
	}
	t.Cleanup(func() {
		var last error
		// 1초가 아닌 30초: nuclei 템플릿 트리 하나에 파일이 1.4만 개 있어 Windows에서
		// RemoveAll 자체에만 수 초가 걸리고 비동기 쓰기 고루틴도 종료될 시간이 필요하다.
		for i := 0; i < 120; i++ {
			if last = os.RemoveAll(dir); last == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		if last != nil {
			t.Errorf("cleanup temp dir %s: %v", dir, last)
		}
	})
	return dir
}
