package server

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// v0.4.27: worker run 내부의 context canceled(provider 흐름 취소 등)는 종국 실패가 아니며
// model_error와 같이 백오프 재시도. 작업 수준 취소는 해당 안 됨(기존 분기가 처리).
func TestIsTransientContextCanceled(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"wrapped canceled", fmt.Errorf("stream: %w", context.Canceled), true},
		{"text match", errors.New("error: context canceled"), true},
		{"other", errors.New("connection reset by peer"), false},
		{"deadline is not cancel", fmt.Errorf("run: %w", context.DeadlineExceeded), false},
	}
	for _, c := range cases {
		if got := isTransientContextCanceled(c.err); got != c.want {
			t.Fatalf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
