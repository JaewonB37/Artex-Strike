package db

import (
	"strings"
	"testing"
)

// cidr는 침투에서 가장 빈번한 자산 조회(「이 대역에 어떤 호스트가 있나」). 이전 DSL에는 없어
// agent가 `ip >= 10.0.0.0`을 시도할 수밖에 없었는데 ip는 문자열 필드라 비교 연산자를 지원 안 함 —
// 실측 「문자열 필드 ip는 연산자 >= 미지원」 24번 + 문법 오류 11번이 모두 이
// 능력 부재 때문.
func TestValidateDSLAcceptsCidr(t *testing.T) {
	for _, ok := range []string{
		"cidr=10.10.0.0/16",
		"cidr==192.168.1.0/24",
		"cidr=10.0.0.0/8 AND port==443",
		"cidr=10.0.0.0/8 OR cidr=172.16.0.0/12",
	} {
		if err := ValidateDSL(ok); err != nil {
			t.Errorf("ValidateDSL(%q) 应通过: %v", ok, err)
		}
	}
}

// cidr 값은 대역이어야 하며 맨 IP나 깨진 문자는 안 됨.
func TestValidateDSLRejectsBadCidr(t *testing.T) {
	for _, bad := range []string{
		"cidr=192.0.2.17",      // 맨 IP이며 대역 아님
		"cidr=not-a-network",   // 깨진 문자
		"cidr=10.10.0.0/16/24", // 구간 하나 많음
	} {
		if err := ValidateDSL(bad); err == nil {
			t.Errorf("ValidateDSL(%q) 应报错", bad)
		}
	}
}

// cidr가 만드는 SQL은 inet 포함 연산(>>=)을 써야 하며 비IP의 ip 값에도 안전
// （try_inet은 22P02를 던지지 않고 NULL 반환).
func TestBuildDSLWhereCidrUsesInetContainment(t *testing.T) {
	node, err := ParseDSL("cidr=10.10.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	where, args, err := buildDSLWhere(node)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(where, "try_inet(ip)") || !strings.Contains(where, ">>=") {
		t.Errorf("where=%q 应当用 try_inet(ip) >>= 网段", where)
	}
	if len(args) != 1 || args[0] != "10.10.0.0/16" {
		t.Errorf("args=%v 应当只有一个网段参数", args)
	}
}

// cidr != 의 의미: 대역 안에 없는 것은 모두 해당(ip가 호스트 이름일 수 있어 NULL도 해당).
func TestBuildDSLWhereCidrNotEqual(t *testing.T) {
	node, err := ParseDSL("cidr!=10.10.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	where, _, err := buildDSLWhere(node)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(where, "NOT") {
		t.Errorf("where=%q 应当带 NOT", where)
	}
}
