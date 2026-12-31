package agent

import (
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// db/asset_dsl.go의 실제 오류 문구로 힌트 분기를 확인한다. 문구만 번역되고 매처가 남으면 여기서 잡힌다.
func TestDSLHintMatchesActualErrors(t *testing.T) {
	for expr, want := range map[string]string{
		"ip>=10.0.0.1":  "문자열 필드",
		"(ip=10.0.0.1":  "표현식은 필드=값",
		"port==notanum": "정수이므로",
	} {
		err := db.ValidateDSL(expr)
		if err == nil {
			t.Fatalf("%q: DSL 오류가 나야 한다", expr)
		}
		if got := dslHint(err.Error()); !strings.Contains(got, want) {
			t.Errorf("%q: 오류 %q의 힌트 = %q, want %q 포함", expr, err, got, want)
		}
	}
}
