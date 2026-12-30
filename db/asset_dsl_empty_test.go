package db

import (
	"strings"
	"testing"
)

// 빈 값 조회: agent가 「포트는 열렸는데 서비스 미식별」 자산을 찾을 수 있어야 함.
//
// 배경: 실측 작업에서 service 자산 2380개 중 2073개가 service_name 빈 값
// （포트는 스캔했지만 서비스 식별 안 함), 이것이 바로 다음에 파야 할 면. agent가 이를
// 볼 수 있어야 함 — 다만 `service_name=`은 모호 일치(ILIKE '%%'는 비어 있지 않은 모든 값에 일치),
// `service_name==""`가 빈 문자열의 정확 일치.
func TestDSLEmptyValueQuery(t *testing.T) {
	node, err := ParseDSL(`service_name==""`)
	if err != nil {
		t.Fatalf("service_name==\"\" 应能解析: %v", err)
	}
	where, args, err := buildDSLWhere(node)
	if err != nil {
		t.Fatalf("构建 where 失败: %v", err)
	}
	if !strings.Contains(where, "service_name") {
		t.Errorf("where 应含 service_name: %s", where)
	}
	// 빈 값은 NULL과 빈 문자열 모두에 일치해야 함: 자산 DB의 많은 HTTP 서비스 service_name이
	// NULL(실측 2180개 중 2073개)이라 ''만 일치하면 아무것도 못 찾음.
	if !strings.Contains(where, "IS NULL") {
		t.Errorf("空值查询应覆盖 NULL: %s", where)
	}
	if !strings.Contains(where, "= ''") {
		t.Errorf("空值查询应覆盖空串: %s", where)
	}
	if len(args) != 0 {
		t.Errorf("空值查询不需要参数,得到 %v", args)
	}
}

// 비어 있지 않은 값의 == 의미는 불변(정확 동등, ILIKE 없음).
func TestDSLEmptyValueDoesNotAffectNonEmpty(t *testing.T) {
	node, err := ParseDSL(`service_name==mysql`)
	if err != nil {
		t.Fatal(err)
	}
	where, args, err := buildDSLWhere(node)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(where, "IS NULL") {
		t.Errorf("非空值不应带 NULL 判定: %s", where)
	}
	if !strings.Contains(where, "= $1") {
		t.Errorf("应为精确等值: %s", where)
	}
	if len(args) != 1 || args[0] != "mysql" {
		t.Errorf("参数应为 mysql,得到 %v", args)
	}
}

// 반대로: service_name=로는 빈 값을 조회할 수 없음(모호 일치라 비어 있지 않은 모든 값에 일치).
// 이 단언은 의미를 고정해 누군가 =도 정확 일치로 바꾸는 것을 방지.
func TestDSLFuzzyEmptyValueDoesNotMatchEmpty(t *testing.T) {
	node, err := ParseDSL(`service_name=`)
	if err == nil {
		where, _, _ := buildDSLWhere(node)
		if !strings.Contains(where, "ILIKE") {
			t.Errorf("= 语义应是模糊匹配(ILIKE): %s", where)
		}
	}
}
