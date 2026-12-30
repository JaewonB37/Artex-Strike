package hosttools

import (
	"regexp"
	"strings"
	"testing"
)

// 미들웨어 전용 도구의 등록 완전성.
//
// 이 도구들은 2026-10-22 「최근 30일 NVD 고위험 취약점이 미들웨어에 집중」
// 조사 결론으로 추가. **패키지 이름**이 원클릭 설치 성공을 직접 결정 — 글자 하나
// 틀리면 「설치를 눌렀는데 아무 일도 없음」.
func TestMiddlewareToolsRegistered(t *testing.T) {
	byName := map[string]Tool{}
	for _, tl := range Catalog() {
		byName[tl.Name] = tl
	}
	// 있어야 하는 미들웨어 도구 → 대응 pip 패키지 이름.
	want := map[string]string{
		"gmqtt":           "gmqtt",
		"paho-mqtt":       "paho-mqtt",
		"pika":            "pika",
		"amqpstorm":       "amqpstorm",
		"confluent-kafka": "confluent-kafka",
		"kombu":           "kombu",
		"pymongo":         "pymongo",
		"pymysql":         "pymysql",
		"psycopg2-binary": "psycopg2-binary",
		"redis-py":        "redis",
		"zeep":            "zeep",
		"python-gitlab":   "python-gitlab",
		"netmiko":         "netmiko",
		"napalm":          "napalm",
		"splunk-sdk":      "splunk-sdk",
	}
	for name, pip := range want {
		tl, ok := byName[name]
		if !ok {
			t.Errorf("中间件工具 %q 未注册", name)
			continue
		}
		if tl.Category != CatMiddleware {
			t.Errorf("工具 %q 的分类=%q，应为 %q", name, tl.Category, CatMiddleware)
		}
		if tl.Kind != KindPip {
			t.Errorf("工具 %q 的安装方式=%q，应为 pip", name, tl.Kind)
		}
		if tl.Pip != pip {
			t.Errorf("工具 %q 的 pip 包名=%q，应为 %q", name, tl.Pip, pip)
		}
	}
}

// 미들웨어 분류는 페이지 그룹 순서에 있어야 함(아니면 프론트가 라벨/순서를 못 받음).
func TestMiddlewareCategoryIsOrdered(t *testing.T) {
	found := false
	for _, c := range categoryOrder {
		if c == CatMiddleware {
			found = true
			break
		}
	}
	if !found {
		t.Error("CatMiddleware 不在 categoryOrder 里——页面不会显示这一组")
	}
	if CategoryLabel(CatMiddleware) == "其他" {
		t.Error("CatMiddleware 没有中文标签")
	}
}

// 알려진 고위험 미들웨어는 모두 대응 프로토콜 도구가 있어야 함.
//
// 근거는 2026-10-22의 최근 30일 NVD 고위험 통계: 미들웨어가 큰 비중.
// 이 테스트는 「어떤 미들웨어를 덮었나」를 잠금 — 새 취약점 유형을 추가할 때 빈틈이 보임.
func TestMiddlewareCoversHighRiskProducts(t *testing.T) {
	// 핵심 미들웨어 → 말을 걸 수 있는 도구가 하나는 있어야 함.
	// 판정: 도구 Pip 이름에 키워드가 있거나 Purpose에 그 미들웨어가 언급.
	coverage := map[string][]string{
		"mqtt":     {"gmqtt", "paho-mqtt"},
		"rabbitmq": {"pika", "amqpstorm"},
		"kafka":    {"confluent-kafka"},
		"mongodb":  {"pymongo"},
		"mysql":    {"pymysql"},
		"postgres": {"psycopg2-binary"},
		"redis":    {"redis-py"},
		"soap":     {"zeep"},
		"gitlab":   {"python-gitlab"},
	}
	byName := map[string]Tool{}
	for _, tl := range Catalog() {
		byName[tl.Name] = tl
	}
	for product, tools := range coverage {
		for _, name := range tools {
			if _, ok := byName[name]; !ok {
				t.Errorf("%s 场景缺少工具 %q", product, name)
			}
		}
	}
}

// pip 레시피는 「이름이 비슷하지만 다른」 패키지를 쓰면 안 됨.
//
// 공급망 방어선: PyPI에는 유명 패키지와 한 글자 차이의 사칭 패키지가 많음(paho 대
// paho-mqtt, request 대 requests, python-dateutil 대 python-dateutil-dc…).
// 틀려도 「패키지 없음」이 아니라 출처 불명 패키지가 설치됨.
func TestMiddlewarePipNamesAreExact(t *testing.T) {
	// 알려진 틀린 표기 → 올바른 표기.
	traps := map[string]string{
		"paho":      "paho-mqtt", // PyPI에는 paho는 없고 paho-mqtt만 있음
		"pika-mqtt": "pika",
		"mongo":     "pymongo",
		"mysql":     "pymysql",
		"psycopg2":  "psycopg2-binary", // psycopg2는 순수 sdist라 원클릭 설치가 컴파일로 퇴화
		"gitlab":    "python-gitlab",
		"redis":     "redis",
		"kafka":     "confluent-kafka",
	}
	byName := map[string]Tool{}
	for _, tl := range Catalog() {
		byName[tl.Name] = tl
	}
	for wrong, right := range traps {
		if _, ok := byName[wrong]; ok {
			// 이 도구가 있으며 Pip은 올바른 것이어야 함.
			if got := byName[wrong].Pip; got != right {
				t.Errorf("工具 %q 的 pip 包名=%q，应为 %q", wrong, got, right)
			}
		}
	}
	// 모든 미들웨어 도구의 pip 패키지 이름은 「순수 이름」(공백으로 나눈 여러 패키지 없음)이며
	// 진짜 PyPI 이름처럼 보여야 함(영숫자와 -_.).
	valid := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	for _, tl := range Catalog() {
		if tl.Category != CatMiddleware {
			continue
		}
		if !valid.MatchString(tl.Pip) {
			t.Errorf("工具 %q 的 pip 包名 %q 不是合法的单包名", tl.Name, tl.Pip)
		}
		if strings.TrimSpace(tl.Pip) == "" {
			t.Errorf("工具 %q 的 pip 包名为空", tl.Name)
		}
	}
}
